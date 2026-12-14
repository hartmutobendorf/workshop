// Copyright (c) 2026 Canonical Ltd
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License version 3 as
// published by the Free Software Foundation.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with this program.  If not, see <http://www.gnu.org/licenses/>.

package workshopstate_test

import (
	"bytes"
	"context"
	"crypto/sha3"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/check.v1"
	"gopkg.in/yaml.v3"

	"github.com/canonical/workshop/internal/dirs"
	"github.com/canonical/workshop/internal/fsutil"
	"github.com/canonical/workshop/internal/interfaces"
	"github.com/canonical/workshop/internal/osutil"
	"github.com/canonical/workshop/internal/overlord"
	"github.com/canonical/workshop/internal/overlord/conflict"
	"github.com/canonical/workshop/internal/overlord/handlersetup"
	"github.com/canonical/workshop/internal/overlord/healthstate"
	"github.com/canonical/workshop/internal/overlord/hookstate"
	"github.com/canonical/workshop/internal/overlord/hookstate/ctlcmd"
	"github.com/canonical/workshop/internal/overlord/ifacestate"
	"github.com/canonical/workshop/internal/overlord/sdkstate"
	"github.com/canonical/workshop/internal/overlord/state"
	"github.com/canonical/workshop/internal/overlord/workshopstate"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/sdk/system"
	"github.com/canonical/workshop/internal/testutil"
	"github.com/canonical/workshop/internal/workshop"
	"github.com/canonical/workshop/internal/workshop/fakebackend"
)

const capabilityServiceYAML = `name: github-service
plugs:
  token:
    interface: secret
  callback:
    interface: tunnel
    endpoint: 9090
slots:
  api:
    interface: tunnel
    endpoint: 8080
`

const capabilityConsumerYAML = `name: consumer-tools
plugs:
  github:
    interface: tunnel
    endpoint: 8080
slots:
  callback:
    interface: tunnel
    endpoint: 9090
`

const (
	capabilityServiceState = "/var/lib/github-service/state"
	capabilityServiceBuild = "/var/lib/github-service/build"
)

var (
	errCapabilitySetup = errors.New("injected capability setup failure")
	errCapabilityStop  = errors.New("injected capability stop failure")
)

type capabilityLifecycleBackend struct {
	*fakebackend.FakeWorkshopBackend
	failStopProject string
}

func (b *capabilityLifecycleBackend) StopWorkshop(ctx context.Context, name string, force bool) error {
	if err := b.FakeWorkshopBackend.StopWorkshop(ctx, name, force); err != nil {
		return err
	}
	if ctx.Value(workshop.ContextProjectId) == b.failStopProject {
		b.failStopProject = ""
		return errCapabilityStop
	}
	return nil
}

type capabilityLifecycleSuite struct {
	testutil.BaseTest
	state            *state.State
	backend          *capabilityLifecycleBackend
	store            *sdk.FakeStore
	storeMetas       map[string]sdk.Meta
	runner           *state.TaskRunner
	engine           *overlord.StateEngine
	manager          *workshopstate.WorkshopManager
	ifaceManager     *ifacestate.InterfaceManager
	hookManager      *hookstate.HookManager
	users            map[string]*user.User
	failServiceSetup bool
	failConsumer     string
}

var _ = check.Suite(&capabilityLifecycleSuite{})

func (s *capabilityLifecycleSuite) SetUpTest(c *check.C) {
	s.BaseTest.SetUpTest(c)
	s.failServiceSetup = false
	s.failConsumer = ""
	s.engine = nil
	s.AddCleanup(func() {
		if s.engine != nil {
			s.engine.Stop()
		}
	})
	s.AddCleanup(testutil.Backup(
		&dirs.DataDir, &dirs.CommonDir, &dirs.CacheDir,
		&dirs.WorkshopStateLockFile, &dirs.WorkshopSSHDir, &dirs.WorkshopSSHConfigDir,
		&dirs.WorkshopTlsDir, &dirs.WorkshopdRunDir, &dirs.WorkshopdLocksDir,
		&dirs.BaseDownloads, &dirs.SdkDownloads,
	))
	dirs.SetRootDir(c.MkDir())
	c.Assert(dirs.CreateDirs(), check.IsNil)
	actual, err := user.Current()
	c.Assert(err, check.IsNil)
	s.users = make(map[string]*user.User)
	for _, name := range []string{"alice", "bob"} {
		s.users[name] = &user.User{Username: name, HomeDir: c.MkDir(), Uid: actual.Uid, Gid: actual.Gid}
	}
	s.AddCleanup(osutil.FakeUserLookup(func(name string) (*user.User, error) {
		if found := s.users[name]; found != nil {
			return found, nil
		}
		return nil, user.UnknownUserError(name)
	}))
	s.AddCleanup(osutil.FakeUserEnvironment(func(*user.User) (map[string]string, error) {
		return nil, nil
	}))
	s.AddCleanup(ifacestate.MockSecurityBackends(nil))
	backend, err := fakebackend.New(c.MkDir())
	c.Assert(err, check.IsNil)
	s.backend = &capabilityLifecycleBackend{FakeWorkshopBackend: backend}
	s.backend.ExecCallback = s.execute
	s.store = sdk.NewFakeStore()
	s.storeMetas = make(map[string]sdk.Meta)
	s.state = state.New(nil)
	s.publishService(c, sdk.R(1), "build-one")
	consumer := capabilitySDKMeta("consumer-tools", sdk.R(1), capabilityConsumerYAML, "consumer")
	s.importSDK(c, consumer, "consumer")
	s.storeMetas[consumer.Name] = consumer
	s.store.SetResolveCallback(sdk.FakeResolve(s.storeMetas))
	systemMeta, err := system.SystemSdkMeta()
	c.Assert(err, check.IsNil)
	s.importSDK(c, *systemMeta, "system")
	s.startEngine(c)
}

func capabilitySDKMeta(name string, revision sdk.Revision, text, build string) sdk.Meta {
	digest := sha3.Sum384([]byte(text + build))
	return sdk.Meta{
		Setup: sdk.Setup{
			Name: name, Revision: revision, Source: sdk.StoreSource,
			PackageID: "CJgdEGpmNHMx6dALcAexfIfai9fpjX9K", Sha3_384: hex.EncodeToString(digest[:]),
		},
		SdkYAML: text,
	}
}

func (s *capabilityLifecycleSuite) artifact(c *check.C, meta sdk.Meta, build string) string {
	root := c.MkDir()
	c.Assert(os.MkdirAll(filepath.Join(root, "meta"), 0o755), check.IsNil)
	c.Assert(os.MkdirAll(filepath.Join(root, "sdk", "hooks"), 0o755), check.IsNil)
	c.Assert(os.WriteFile(filepath.Join(root, "meta", "sdk.yaml"), []byte(meta.SdkYAML), 0o644), check.IsNil)
	c.Assert(os.WriteFile(filepath.Join(root, "sdk", "payload"), []byte(build), 0o644), check.IsNil)
	if meta.Name == "github-service" {
		for _, hook := range []hookstate.WorkshopHookType{hookstate.SetupBase, hookstate.SetupProject, hookstate.SaveState, hookstate.RestoreState, hookstate.CheckHealth} {
			c.Assert(os.WriteFile(filepath.Join(root, "sdk", "hooks", hook.String()), []byte("#!/bin/sh\n"), 0o755), check.IsNil)
		}
	} else if meta.Name == "consumer-tools" {
		c.Assert(os.WriteFile(filepath.Join(root, "sdk", "hooks", hookstate.CheckHealth.String()), []byte("#!/bin/sh\n"), 0o755), check.IsNil)
	}
	return root
}

func (s *capabilityLifecycleSuite) importSDK(c *check.C, meta sdk.Meta, build string) {
	artifact, err := os.Open(s.artifact(c, meta, build))
	c.Assert(err, check.IsNil)
	defer artifact.Close()
	c.Assert(s.backend.ImportSdk(context.Background(), meta, artifact), check.IsNil)
}

func (s *capabilityLifecycleSuite) publishService(c *check.C, revision sdk.Revision, build string) {
	meta := capabilitySDKMeta("github-service", revision, capabilityServiceYAML, build)
	s.importSDK(c, meta, build)
	s.storeMetas[meta.Name] = meta
	s.store.SetResolveCallback(sdk.FakeResolve(s.storeMetas))
}

func (s *capabilityLifecycleSuite) publishTry(c *check.C, owner, build string) {
	meta := capabilitySDKMeta("github-service", sdk.R(0), capabilityServiceYAML, build)
	root := s.artifact(c, meta, build)
	data := workshop.UserDataRootDir(s.users[owner].HomeDir, nil)
	path := filepath.Join(workshop.TrySdkDir(data, "github-service"), "github-service_all.sdk")
	c.Assert(os.MkdirAll(filepath.Dir(path), 0o755), check.IsNil)
	// The fake backend imports a directory named by the artifact's contents.
	// Each build root is immutable, just like an imported real SDK volume.
	c.Assert(os.WriteFile(path, []byte(root), 0o644), check.IsNil)
	c.Assert(os.WriteFile(path+".yaml", []byte(meta.SdkYAML), 0o644), check.IsNil)
	c.Assert(os.WriteFile(path+".sha3-384", []byte(meta.Sha3_384), 0o644), check.IsNil)
}

func (s *capabilityLifecycleSuite) startEngine(c *check.C) {
	workshop.ReplaceBackend(s.state, s.backend)
	sdk.ReplaceStore(s.state, s.store)
	s.runner = state.NewTaskRunner(s.state)
	s.ifaceManager = ifacestate.New(s.state, s.runner)
	sdkManager := sdkstate.New(s.state, s.runner, s.ifaceManager.Repository())
	s.hookManager = hookstate.New(s.state, s.runner)
	healthstate.Init(s.hookManager)
	s.manager = workshopstate.New(s.state, s.runner)
	s.engine = overlord.NewStateEngine(s.state)
	for _, manager := range []overlord.StateManager{s.ifaceManager, sdkManager, s.hookManager, s.manager, s.runner} {
		s.engine.AddManager(manager)
	}
	c.Assert(s.engine.StartUp(), check.IsNil)
}

func (s *capabilityLifecycleSuite) project(c *check.C, owner string) (context.Context, workshop.Project) {
	ctx := context.WithValue(context.Background(), workshop.ContextUser, owner)
	project, _, err := s.backend.CreateOrLoadProject(ctx, c.MkDir())
	c.Assert(err, check.IsNil)
	return context.WithValue(ctx, workshop.ContextProjectId, project.ProjectId), *project
}

func capabilityRequirement(name string) workshop.CapabilityRequirement {
	return workshop.CapabilityRequirement{
		Name: name, Base: "ubuntu@24.04",
		Sdks: []workshop.SdkRecord{
			{Name: "github-service"},
			{Name: "system", Slots: map[string]any{"github-token": map[string]any{
				"interface": "secret", "attributes": map[string]any{"application": "workshop-capability-test", "account": "readonly"},
			}}},
		},
		Connections: []workshop.Connection{{
			PlugRef: workshop.PlugRef{Sdk: "github-service", Name: "token"},
			SlotRef: workshop.PlugRef{Sdk: "system", Name: "github-token"},
		}},
	}
}

func capabilityDefinition(name string, requirements ...workshop.CapabilityRequirement) *workshop.File {
	file := &workshop.File{Name: name, Base: "ubuntu@24.04", Sdks: []workshop.SdkRecord{{Name: "consumer-tools"}}, Capabilities: requirements}
	for _, requirement := range requirements {
		file.Connections = append(file.Connections, workshop.Connection{
			PlugRef: workshop.PlugRef{Sdk: "consumer-tools", Name: "github"},
			SlotRef: workshop.PlugRef{Capability: requirement.Name, Sdk: "github-service", Name: "api"},
		})
	}
	return file
}

func (s *capabilityLifecycleSuite) definition(c *check.C, project workshop.Project, file *workshop.File) {
	text, err := yaml.Marshal(file)
	c.Assert(err, check.IsNil)
	path := workshop.Filepath(project.Path, file.Name)
	c.Assert(os.MkdirAll(filepath.Dir(path), 0o755), check.IsNil)
	c.Assert(os.WriteFile(path, text, 0o644), check.IsNil)
}

func setCapabilityTestManifest(change *state.Change, manifest workshopstate.Manifest, age handlersetup.Age) {
	handlersetup.SetWorkshopFile(change, manifest.File, age)
	change.Set(handlersetup.WorkshopFormatKey(manifest.File.Name, age), manifest.Format)
	change.Set(handlersetup.WorkshopBaseKey(manifest.File.Name, age), manifest.Image)
	change.Set(handlersetup.WorkshopSdksKey(manifest.File.Name, age), manifest.Sdks)
}

func (s *capabilityLifecycleSuite) operation(c *check.C, ctx context.Context, project workshop.Project, action string, names []string, mode conflict.Mode) *state.Change {
	s.state.Lock()
	defer s.state.Unlock()
	var current, latest, stashed []workshopstate.Manifest
	var tasks []*state.TaskSet
	var err error
	switch action {
	case "launch":
		latest, err = s.manager.LaunchManifests(ctx, project, names)
		c.Assert(err, check.IsNil)
		tasks, err = s.manager.LaunchMany(ctx, project, latest)
	case "refresh":
		current, latest, err = s.manager.RefreshManifests(ctx, project, names, conflict.RefreshUpdate)
		c.Assert(err, check.IsNil)
		tasks, err = s.manager.RefreshMany(ctx, project, current, latest, conflict.RefreshUpdate)
	case "start":
		tasks, err = s.manager.StartMany(ctx, names, project.ProjectId)
	case "stop":
		tasks, err = s.manager.StopMany(ctx, names, project.ProjectId)
	case "remove":
		var running map[string]bool
		stashed, current, running, err = s.manager.RemoveManifests(ctx, project.ProjectId, names)
		c.Assert(err, check.IsNil)
		tasks, err = s.manager.RemoveMany(ctx, project, stashed, current, running)
	default:
		c.Fatalf("unsupported test operation %q", action)
	}
	c.Assert(err, check.IsNil)
	change := s.state.NewChange(action, "Reconcile capability lifecycle")
	change.Set("user", ctx.Value(workshop.ContextUser))
	change.Set("project-id", project.ProjectId)
	change.Set("wait-setup", conflict.ChangeSetup{Mode: mode.String()})
	for age, manifests := range map[handlersetup.Age][]workshopstate.Manifest{
		handlersetup.OldWorkshop: current, handlersetup.NewWorkshop: latest, handlersetup.OldStash: stashed,
	} {
		for _, manifest := range manifests {
			setCapabilityTestManifest(change, manifest, age)
		}
	}
	for _, taskset := range tasks {
		change.AddAll(taskset)
	}
	if len(change.Tasks()) == 0 {
		change.SetStatus(state.DoneStatus)
	}
	return change
}

func (s *capabilityLifecycleSuite) withState(f func()) {
	s.state.Lock()
	defer s.state.Unlock()
	f()
}

func (s *capabilityLifecycleSuite) advance(c *check.C, change *state.Change, done func(*state.Change) bool) {
	for range 500 {
		c.Assert(s.engine.Ensure(), check.IsNil)
		s.engine.Wait()
		finished := false
		s.withState(func() { finished = done(change) })
		if finished {
			return
		}
	}
	s.state.Lock()
	defer s.state.Unlock()
	for _, task := range change.Tasks() {
		c.Logf("%s %s: %v", task.Kind(), task.Status(), task.Log())
	}
	c.Fatalf("change %s did not reach expected state: %s (%v)", change.ID(), change.Status(), change.Err())
}

func (s *capabilityLifecycleSuite) settle(c *check.C, change *state.Change) {
	s.advance(c, change, func(change *state.Change) bool {
		if !change.IsReady() {
			return false
		}
		for _, task := range change.Tasks() {
			if task.Kind() == "begin-capability-reconcile" {
				var pending bool
				c.Assert(task.Get("capability-cleanup-pending", &pending), check.IsNil)
				if pending {
					return false
				}
			}
		}
		return true
	})
}

func (s *capabilityLifecycleSuite) run(c *check.C, ctx context.Context, project workshop.Project, action string, names ...string) *state.Change {
	change := s.operation(c, ctx, project, action, names, conflict.ChangeTransactional)
	s.settle(c, change)
	s.state.Lock()
	defer s.state.Unlock()
	c.Assert(change.Err(), check.IsNil)
	return change
}

func (s *capabilityLifecycleSuite) launch(c *check.C, ctx context.Context, project workshop.Project, file *workshop.File) {
	s.definition(c, project, file)
	s.run(c, ctx, project, "launch", file.Name)
}

func (s *capabilityLifecycleSuite) runtime(c *check.C, owner, name string) (context.Context, *workshop.Workshop, fsutil.Fs) {
	ctx := context.WithValue(context.Background(), workshop.ContextUser, owner)
	ctx = context.WithValue(ctx, workshop.ContextProjectId, sdk.CapabilityProjectID(owner))
	runtime, err := s.backend.Workshop(ctx, name)
	c.Assert(err, check.IsNil)
	filesystem, err := s.backend.WorkshopFs(ctx, name)
	c.Assert(err, check.IsNil)
	return ctx, runtime, filesystem
}

func (s *capabilityLifecycleSuite) record(c *check.C, owner, name string) workshop.CapabilityState {
	s.state.Lock()
	defer s.state.Unlock()
	records, err := workshop.CapabilityStates(s.state)
	c.Assert(err, check.IsNil)
	record, exists := records[workshop.CapabilityKey(owner, name)]
	c.Assert(exists, check.Equals, true)
	return record
}

func (s *capabilityLifecycleSuite) connections(c *check.C) map[string]ifacestate.ConnectionState {
	s.state.Lock()
	defer s.state.Unlock()
	connections, err := ifacestate.ConnectionStates(s.state)
	c.Assert(err, check.IsNil)
	return connections
}

func serviceConnection(project workshop.Project, consumer, owner, capability string) interfaces.ConnRef {
	return interfaces.ConnRef{
		PlugRef: sdk.PlugRef{ProjectId: project.ProjectId, Workshop: consumer, Sdk: "consumer-tools", Name: "github"},
		SlotRef: sdk.SlotRef{ProjectId: sdk.CapabilityProjectID(owner), Workshop: capability, Sdk: "github-service", Name: "api"},
	}
}

func secretConnection(owner, capability string) interfaces.ConnRef {
	project := sdk.CapabilityProjectID(owner)
	return interfaces.ConnRef{
		PlugRef: sdk.PlugRef{ProjectId: project, Workshop: capability, Sdk: "github-service", Name: "token"},
		SlotRef: sdk.SlotRef{ProjectId: project, Workshop: capability, Sdk: "system", Name: "github-token"},
	}
}

func (s *capabilityLifecycleSuite) connect(c *check.C, ctx context.Context, plugWorkshop, slotWorkshop *workshop.Workshop, connection interfaces.ConnRef) {
	var change *state.Change
	s.withState(func() {
		tasks, err := ifacestate.Connect(s.state, plugWorkshop, slotWorkshop, &connection)
		c.Assert(err, check.IsNil)
		change = s.state.NewChange("connect", "Authorize capability connection")
		change.Set("user", ctx.Value(workshop.ContextUser))
		change.AddAll(tasks)
	})
	s.settle(c, change)
	s.state.Lock()
	defer s.state.Unlock()
	c.Assert(change.Err(), check.IsNil)
}

func (s *capabilityLifecycleSuite) grant(c *check.C, owner, name string) interfaces.ConnRef {
	ctx, runtime, _ := s.runtime(c, owner, name)
	connection := secretConnection(owner, name)
	s.connect(c, ctx, runtime, runtime, connection)
	return connection
}

func writeCapabilityState(c *check.C, filesystem fsutil.Fs, value string) {
	c.Assert(filesystem.MkdirAll(filepath.Dir(capabilityServiceState), 0o700), check.IsNil)
	c.Assert(filesystem.WriteFile(capabilityServiceState, []byte(value), 0o600), check.IsNil)
}

func assertCapabilityFile(c *check.C, filesystem fsutil.Fs, path, value string) {
	content, err := filesystem.ReadFile(path)
	c.Assert(err, check.IsNil)
	c.Assert(string(content), check.Equals, value)
}

func (s *capabilityLifecycleSuite) execute(ctx context.Context, name string, execution *workshop.Execution) (workshop.ExecContext, error) {
	return workshop.ExecContext{Environment: execution.Environment, WaitExecution: func(context.Context) error {
		if len(execution.Command) == 0 {
			return nil
		}
		hook := filepath.Base(execution.Command[len(execution.Command)-1])
		if execution.Environment["SDK"] == sdk.SdkDir("consumer-tools") && hook == hookstate.CheckHealth.String() && name == s.failConsumer {
			return errors.New("injected consumer health failure")
		}
		service := execution.Environment["SDK"] == sdk.SdkDir("github-service")
		if service && !sdk.IsCapabilityProjectID(ctx.Value(workshop.ContextProjectId).(string)) {
			return errors.New("capability SDK executed in a consumer")
		}
		if hook == hookstate.CheckHealth.String() {
			hookContext, err := s.hookManager.Context(execution.Environment["WORKSHOP_COOKIE"])
			if err != nil {
				return err
			}
			_, _, err = ctlcmd.Run(ctx, hookContext, []string{"set-health", "okay"})
			return err
		}
		if !service {
			return nil
		}
		filesystem, err := s.backend.WorkshopFs(ctx, name)
		if err != nil {
			return err
		}
		switch hook {
		case hookstate.SetupBase.String():
			if err := filesystem.MkdirAll(filepath.Dir(capabilityServiceState), 0o700); err != nil {
				return err
			}
			build, err := filesystem.ReadFile(filepath.Join(sdk.SdkDir("github-service"), "sdk", "payload"))
			if err != nil {
				return err
			}
			if err := filesystem.WriteFile(capabilityServiceBuild, build, 0o600); err != nil {
				return err
			}
			if s.failServiceSetup {
				if err := filesystem.WriteFile(capabilityServiceState, []byte("corrupted-by-failed-update"), 0o600); err != nil {
					return err
				}
				return errCapabilitySetup
			}
		case hookstate.SetupProject.String():
			return errors.New("capability inherited project setup")
		case hookstate.SaveState.String():
			value, err := filesystem.ReadFile(capabilityServiceState)
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			dir := execution.Environment["SDK_STATE_DIR"]
			if err := filesystem.MkdirAll(dir, 0o700); err != nil {
				return err
			}
			return filesystem.WriteFile(filepath.Join(dir, "state"), value, 0o600)
		case hookstate.RestoreState.String():
			value, err := filesystem.ReadFile(filepath.Join(execution.Environment["SDK_STATE_DIR"], "state"))
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			return filesystem.WriteFile(capabilityServiceState, value, 0o600)
		}
		return nil
	}}, nil
}

func (s *capabilityLifecycleSuite) TestCapabilitiesShareExplicitUserNameAndIsolatePayload(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	s.launch(c, ctxA, projectA, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	s.launch(c, ctxB, projectB, capabilityDefinition("beta", capabilityRequirement("github-readonly")))
	_, runtime, filesystem := s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Running, check.Equals, true)
	assertCapabilityFile(c, filesystem, filepath.Join(sdk.SdkDir("github-service"), "sdk", "payload"), "build-one")
	_, err := filesystem.Stat(workshop.WorkshopProjectPath)
	c.Assert(os.IsNotExist(err), check.Equals, true)
	for _, consumer := range []struct {
		ctx  context.Context
		name string
	}{{ctxA, "alpha"}, {ctxB, "beta"}} {
		fs, err := s.backend.WorkshopFs(consumer.ctx, consumer.name)
		c.Assert(err, check.IsNil)
		_, err = fs.Stat(sdk.SdkDir("github-service"))
		c.Assert(os.IsNotExist(err), check.Equals, true)
	}
	record := s.record(c, "alice", "github-readonly")
	c.Assert(record.Declared, check.HasLen, 2)
	c.Assert(record.Running, check.HasLen, 2)
	c.Assert(s.backend.Workshops[sdk.CapabilityProjectID("alice")], check.HasLen, 1)
	s.launch(c, ctxA, projectA, capabilityDefinition("admin", capabilityRequirement("github-admin")))
	c.Assert(s.backend.Workshops[sdk.CapabilityProjectID("alice")], check.HasLen, 2)
	ctxBob, projectBob := s.project(c, "bob")
	s.launch(c, ctxBob, projectBob, capabilityDefinition("bob", capabilityRequirement("github-readonly")))
	_, bobRuntime, _ := s.runtime(c, "bob", "github-readonly")
	c.Assert(bobRuntime.User, check.Equals, "bob")
	c.Assert(s.record(c, "bob", "github-readonly").Declared, check.HasLen, 1)
	guessed := context.WithValue(ctxBob, workshop.ContextProjectId, sdk.CapabilityProjectID("alice"))
	_, err = s.backend.Workshop(guessed, "github-readonly")
	c.Assert(err, check.NotNil)
	projects, err := s.backend.Projects(context.Background())
	c.Assert(err, check.IsNil)
	for _, owned := range projects {
		for _, project := range owned {
			c.Assert(sdk.IsCapabilityProjectID(project.ProjectId), check.Equals, false)
		}
	}
}

func (s *capabilityLifecycleSuite) TestCapabilityAndConsumerIdenticalNamesUseDistinctManifests(c *check.C) {
	ctx, project := s.project(c, "alice")
	s.launch(c, ctx, project, capabilityDefinition("github-readonly", capabilityRequirement("github-readonly")))
	_, runtime, filesystem := s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Sdks["github-service"].Name, check.Equals, "github-service")
	_, exists := runtime.Sdks["consumer-tools"]
	c.Assert(exists, check.Equals, false)
	assertCapabilityFile(c, filesystem, capabilityServiceBuild, "build-one")
	consumer, err := s.backend.Workshop(ctx, "github-readonly")
	c.Assert(err, check.IsNil)
	c.Assert(consumer.Sdks["consumer-tools"].Name, check.Equals, "consumer-tools")
	_, exists = consumer.Sdks["github-service"]
	c.Assert(exists, check.Equals, false)
}

func (s *capabilityLifecycleSuite) TestCapabilityDeclarationConflictsBeforeMutation(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	s.launch(c, ctxA, projectA, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	grant := s.grant(c, "alice", "github-readonly")
	_, _, filesystem := s.runtime(c, "alice", "github-readonly")
	writeCapabilityState(c, filesystem, "preserve-on-conflict")
	for _, mutate := range []func(*workshop.CapabilityRequirement){
		func(requirement *workshop.CapabilityRequirement) { requirement.Base = "ubuntu@26.04" },
		func(requirement *workshop.CapabilityRequirement) { requirement.Sdks[0].Source = sdk.TrySource },
		func(requirement *workshop.CapabilityRequirement) {
			requirement.Sdks[1].Slots["github-token"].(map[string]any)["attributes"] = map[string]any{"account": "admin"}
		},
	} {
		requirement := capabilityRequirement("github-readonly")
		mutate(&requirement)
		s.definition(c, projectB, capabilityDefinition("beta", requirement))
		s.withState(func() {
			before := s.state.TaskCount()
			_, err := s.manager.LaunchManifests(ctxB, projectB, []string{"beta"})
			c.Assert(err, check.NotNil)
			c.Assert(strings.Contains(err.Error(), "github-readonly"), check.Equals, true)
			c.Assert(s.state.TaskCount(), check.Equals, before)
		})
		_, runtime, fs := s.runtime(c, "alice", "github-readonly")
		c.Assert(runtime.Running, check.Equals, true)
		assertCapabilityFile(c, fs, capabilityServiceState, "preserve-on-conflict")
		_, connected := s.connections(c)[grant.ID()]
		c.Assert(connected, check.Equals, true)
	}
}

func (s *capabilityLifecycleSuite) TestCapabilityEndpointDefaultsShareOneRuntime(c *check.C) {
	for i, endpoint := range []any{8080, "localhost:8080", "127.0.0.1:8080/tcp"} {
		ctx, project := s.project(c, "alice")
		requirement := capabilityRequirement("github-readonly")
		requirement.Sdks[0].Slots = map[string]any{"status": map[string]any{"interface": "tunnel", "endpoint": endpoint}}
		s.launch(c, ctx, project, capabilityDefinition(fmt.Sprintf("consumer%d", i), requirement))
	}
	c.Assert(s.backend.Workshops[sdk.CapabilityProjectID("alice")], check.HasLen, 1)
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 3)
}

func (s *capabilityLifecycleSuite) TestProjectLocalCapabilityRecipesRetainSourceOrigin(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	for _, project := range []workshop.Project{projectA, projectB} {
		root := workshop.ProjectSdkPath(project.Path, "github-service")
		c.Assert(os.MkdirAll(root, 0o755), check.IsNil)
		c.Assert(os.WriteFile(filepath.Join(root, "sdk.yaml"), []byte(capabilityServiceYAML), 0o644), check.IsNil)
	}
	requirement := capabilityRequirement("github-readonly")
	requirement.Sdks[0].Source = sdk.ProjectSource
	s.launch(c, ctxA, projectA, capabilityDefinition("alpha", requirement))
	s.definition(c, projectB, capabilityDefinition("beta", requirement))
	s.state.Lock()
	_, err := s.manager.LaunchManifests(ctxB, projectB, []string{"beta"})
	s.state.Unlock()
	c.Assert(err, check.NotNil)
	c.Assert(strings.Contains(err.Error(), "github-readonly"), check.Equals, true)
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 1)
}

func (s *capabilityLifecycleSuite) TestCapabilityIdleRetentionAndFinalRelease(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	s.launch(c, ctxA, projectA, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	s.launch(c, ctxB, projectB, capabilityDefinition("beta", capabilityRequirement("github-readonly")))
	_, _, filesystem := s.runtime(c, "alice", "github-readonly")
	writeCapabilityState(c, filesystem, "retained-service-state")
	s.run(c, ctxA, projectA, "stop", "alpha")
	_, runtime, _ := s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Running, check.Equals, true)
	c.Assert(s.record(c, "alice", "github-readonly").Running, check.HasLen, 1)
	s.run(c, ctxB, projectB, "stop", "beta")
	_, runtime, filesystem = s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Running, check.Equals, false)
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 2)
	assertCapabilityFile(c, filesystem, capabilityServiceState, "retained-service-state")
	s.run(c, ctxA, projectA, "start", "alpha")
	_, runtime, filesystem = s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Running, check.Equals, true)
	assertCapabilityFile(c, filesystem, capabilityServiceState, "retained-service-state")
	s.run(c, ctxA, projectA, "remove", "alpha")
	capctx, runtime, _ := s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Running, check.Equals, false)
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 1)
	s.run(c, ctxB, projectB, "remove", "beta")
	_, err := s.backend.Workshop(capctx, "github-readonly")
	c.Assert(errors.Is(err, workshop.ErrWorkshopNotLaunched), check.Equals, true)
	s.state.Lock()
	records, err := workshop.CapabilityStates(s.state)
	s.state.Unlock()
	c.Assert(err, check.IsNil)
	_, exists := records[workshop.CapabilityKey("alice", "github-readonly")]
	c.Assert(exists, check.Equals, false)
	_, err = s.backend.Sdk(ctxA, s.storeMetas["github-service"].Setup)
	c.Assert(err, check.IsNil)
	c.Assert(s.connections(c), check.HasLen, 0)
}

func (s *capabilityLifecycleSuite) TestSharedCapabilityRefreshRetainsStateAndConnections(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	s.launch(c, ctxA, projectA, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	s.launch(c, ctxB, projectB, capabilityDefinition("beta", capabilityRequirement("github-readonly")))
	grant := s.grant(c, "alice", "github-readonly")
	_, _, filesystem := s.runtime(c, "alice", "github-readonly")
	writeCapabilityState(c, filesystem, "state-across-sdk-update")
	launches := len(s.backend.LaunchOrRebuildCalls)
	s.run(c, ctxB, projectB, "stop", "beta")
	s.publishService(c, sdk.R(2), "build-two")
	s.run(c, ctxA, projectA, "refresh", "alpha")
	_, runtime, filesystem := s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Sdks["github-service"].Revision, check.Equals, sdk.R(2))
	assertCapabilityFile(c, filesystem, capabilityServiceBuild, "build-two")
	assertCapabilityFile(c, filesystem, capabilityServiceState, "state-across-sdk-update")
	c.Assert(len(s.backend.LaunchOrRebuildCalls), check.Equals, launches)
	consumerB, err := s.backend.Workshop(ctxB, "beta")
	c.Assert(err, check.IsNil)
	c.Assert(consumerB.Running, check.Equals, false)
	connections := s.connections(c)
	for _, connection := range []interfaces.ConnRef{grant, serviceConnection(projectA, "alpha", "alice", "github-readonly"), serviceConnection(projectB, "beta", "alice", "github-readonly")} {
		_, exists := connections[connection.ID()]
		c.Assert(exists, check.Equals, true, check.Commentf("connection %s", connection.ID()))
	}
	s.run(c, ctxB, projectB, "start", "beta")
	c.Assert(s.record(c, "alice", "github-readonly").Running, check.HasLen, 2)
	for _, call := range s.backend.SnapshotCalls {
		c.Assert(slices.ContainsFunc(call.Snapshot.Sdks, func(content sdk.ContentID) bool { return content.Name == "github-service" }), check.Equals, false)
	}
}

func (s *capabilityLifecycleSuite) assertSharedRefreshRollback(c *check.C, mode conflict.Mode) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	s.launch(c, ctxA, projectA, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	s.launch(c, ctxB, projectB, capabilityDefinition("beta", capabilityRequirement("github-readonly")))
	grant := s.grant(c, "alice", "github-readonly")
	_, _, filesystem := s.runtime(c, "alice", "github-readonly")
	writeCapabilityState(c, filesystem, "previous-service-state")
	s.publishService(c, sdk.R(2), "failed-build")
	s.failServiceSetup = true
	change := s.operation(c, ctxA, projectA, "refresh", []string{"alpha"}, mode)
	s.settle(c, change)
	s.withState(func() {
		c.Assert(change.Status(), check.Equals, state.ErrorStatus)
		c.Assert(change.Err(), check.ErrorMatches, "(?s).*injected capability setup failure.*")
		if mode == conflict.ChangeWaitOnError {
			warnings := s.state.AllWarnings()
			c.Assert(slices.ContainsFunc(warnings, func(warning *state.Warning) bool {
				return strings.Contains(warning.String(), "Capability reconciliation is always transactional")
			}), check.Equals, true)
		}
	})
	_, runtime, filesystem := s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Running, check.Equals, true)
	c.Assert(runtime.Sdks["github-service"].Revision, check.Equals, sdk.R(1))
	assertCapabilityFile(c, filesystem, capabilityServiceBuild, "build-one")
	assertCapabilityFile(c, filesystem, capabilityServiceState, "previous-service-state")
	record := s.record(c, "alice", "github-readonly")
	c.Assert(record.Declared, check.HasLen, 2)
	c.Assert(record.Running, check.HasLen, 2)
	connections := s.connections(c)
	for _, connection := range []interfaces.ConnRef{grant, serviceConnection(projectA, "alpha", "alice", "github-readonly"), serviceConnection(projectB, "beta", "alice", "github-readonly")} {
		_, exists := connections[connection.ID()]
		c.Assert(exists, check.Equals, true, check.Commentf("connection %s", connection.ID()))
	}
	for _, consumer := range []struct {
		ctx  context.Context
		name string
	}{{ctxA, "alpha"}, {ctxB, "beta"}} {
		runtime, err := s.backend.Workshop(consumer.ctx, consumer.name)
		c.Assert(err, check.IsNil)
		c.Assert(runtime.Running, check.Equals, true)
	}
}

func (s *capabilityLifecycleSuite) TestSharedCapabilityRefreshFailureRestoresPriorConsumers(c *check.C) {
	s.assertSharedRefreshRollback(c, conflict.ChangeTransactional)
}

func (s *capabilityLifecycleSuite) TestWaitOnErrorWarnsAndRestoresSharedServiceImmediately(c *check.C) {
	s.assertSharedRefreshRollback(c, conflict.ChangeWaitOnError)
}

func (s *capabilityLifecycleSuite) TestFailedConsumerLaunchLeavesExistingCapabilityIntact(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	s.launch(c, ctxB, projectB, capabilityDefinition("beta", capabilityRequirement("github-readonly")))
	grant := s.grant(c, "alice", "github-readonly")
	_, _, filesystem := s.runtime(c, "alice", "github-readonly")
	writeCapabilityState(c, filesystem, "owned-by-beta")
	launches := len(s.backend.LaunchOrRebuildCalls)
	s.definition(c, projectA, capabilityDefinition("broken", capabilityRequirement("github-readonly")))
	s.failConsumer = "broken"
	change := s.operation(c, ctxA, projectA, "launch", []string{"broken"}, conflict.ChangeTransactional)
	s.settle(c, change)
	s.withState(func() {
		c.Assert(change.Err(), check.ErrorMatches, "(?s).*injected consumer health failure.*")
	})
	_, runtime, filesystem := s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Running, check.Equals, true)
	assertCapabilityFile(c, filesystem, capabilityServiceState, "owned-by-beta")
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 1)
	c.Assert(s.record(c, "alice", "github-readonly").Running, check.HasLen, 1)
	_, connected := s.connections(c)[grant.ID()]
	c.Assert(connected, check.Equals, true)
	_, err := s.backend.Workshop(ctxA, "broken")
	c.Assert(errors.Is(err, workshop.ErrWorkshopNotLaunched), check.Equals, true)
	c.Assert(len(s.backend.LaunchOrRebuildCalls), check.Equals, launches+1)
}

func (s *capabilityLifecycleSuite) TestTrialBuildContentIdentityAndSharedUpdate(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	s.publishTry(c, "alice", "try-one")
	requirement := capabilityRequirement("github-readonly")
	requirement.Sdks[0].Source = sdk.TrySource
	s.launch(c, ctxA, projectA, capabilityDefinition("alpha", requirement))
	s.launch(c, ctxB, projectB, capabilityDefinition("beta", requirement))
	_, runtime, filesystem := s.runtime(c, "alice", "github-readonly")
	first := runtime.Sdks["github-service"]
	c.Assert(first.Revision.Local(), check.Equals, true)
	assertCapabilityFile(c, filesystem, capabilityServiceBuild, "try-one")
	writes := len(s.backend.ExecCalls)
	s.publishTry(c, "alice", "try-one")
	s.run(c, ctxA, projectA, "refresh", "alpha")
	_, runtime, _ = s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Sdks["github-service"].Revision, check.Equals, first.Revision)
	c.Assert(len(s.backend.ExecCalls), check.Equals, writes)
	s.publishTry(c, "alice", "try-two")
	s.run(c, ctxA, projectA, "refresh", "alpha")
	_, runtime, filesystem = s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Sdks["github-service"].Revision.N < first.Revision.N, check.Equals, true)
	assertCapabilityFile(c, filesystem, capabilityServiceBuild, "try-two")
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 2)
}

func (s *capabilityLifecycleSuite) TestConcurrentOperationsReserveIdentityThroughCleanup(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	s.definition(c, projectA, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	s.definition(c, projectB, capabilityDefinition("beta", capabilityRequirement("github-readonly")))
	change := s.operation(c, ctxA, projectA, "launch", []string{"alpha"}, conflict.ChangeTransactional)
	assertConflict := func() {
		s.state.Lock()
		defer s.state.Unlock()
		before := s.state.TaskCount()
		_, err := s.manager.LaunchManifests(ctxB, projectB, []string{"beta"})
		c.Assert(err, check.NotNil)
		c.Assert(s.state.TaskCount(), check.Equals, before)
	}
	assertConflict()
	s.advance(c, change, func(change *state.Change) bool { return change.IsReady() })
	assertConflict()
	s.settle(c, change)
	s.run(c, ctxB, projectB, "launch", "beta")
	c.Assert(s.backend.Workshops[sdk.CapabilityProjectID("alice")], check.HasLen, 1)
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 2)
}

func (s *capabilityLifecycleSuite) TestRestartRetainsActiveStoppedReferencesAndGrants(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	s.launch(c, ctxA, projectA, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	s.launch(c, ctxB, projectB, capabilityDefinition("beta", capabilityRequirement("github-readonly")))
	grant := s.grant(c, "alice", "github-readonly")
	s.run(c, ctxB, projectB, "stop", "beta")
	_, _, filesystem := s.runtime(c, "alice", "github-readonly")
	writeCapabilityState(c, filesystem, "persistent-across-daemon-exit")
	s.engine.Stop()
	s.state.Lock()
	encoded, err := json.Marshal(s.state)
	s.state.Unlock()
	c.Assert(err, check.IsNil)
	s.state, err = state.ReadState(nil, bytes.NewReader(encoded))
	c.Assert(err, check.IsNil)
	s.startEngine(c)
	c.Assert(s.engine.Ensure(), check.IsNil)
	s.engine.Wait()
	_, runtime, filesystem := s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Running, check.Equals, true)
	assertCapabilityFile(c, filesystem, capabilityServiceState, "persistent-across-daemon-exit")
	record := s.record(c, "alice", "github-readonly")
	c.Assert(record.Declared, check.HasLen, 2)
	c.Assert(record.Running, check.HasLen, 1)
	connections := s.connections(c)
	for _, connection := range []interfaces.ConnRef{grant, serviceConnection(projectA, "alpha", "alice", "github-readonly"), serviceConnection(projectB, "beta", "alice", "github-readonly")} {
		_, exists := connections[connection.ID()]
		c.Assert(exists, check.Equals, true)
	}
	consumerB, err := s.backend.Workshop(ctxB, "beta")
	c.Assert(err, check.IsNil)
	c.Assert(consumerB.Running, check.Equals, false)
	s.run(c, ctxB, projectB, "start", "beta")
	c.Assert(s.record(c, "alice", "github-readonly").Running, check.HasLen, 2)
}

func (s *capabilityLifecycleSuite) TestChangedSelectorRevokesGrantUntilExplicitReconnect(c *check.C) {
	ctx, project := s.project(c, "alice")
	s.launch(c, ctx, project, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	connection := secretConnection("alice", "github-readonly")
	_, connected := s.connections(c)[connection.ID()]
	c.Assert(connected, check.Equals, false)
	s.grant(c, "alice", "github-readonly")
	s.publishService(c, sdk.R(2), "build-two")
	s.run(c, ctx, project, "refresh", "alpha")
	_, connected = s.connections(c)[connection.ID()]
	c.Assert(connected, check.Equals, true)
	requirement := capabilityRequirement("github-readonly")
	requirement.Sdks[1].Slots["github-token"].(map[string]any)["attributes"] = map[string]any{"account": "changed-selector"}
	s.definition(c, project, capabilityDefinition("alpha", requirement))
	s.run(c, ctx, project, "refresh", "alpha")
	_, connected = s.connections(c)[connection.ID()]
	c.Assert(connected, check.Equals, false)
	s.grant(c, "alice", "github-readonly")
	_, connected = s.connections(c)[connection.ID()]
	c.Assert(connected, check.Equals, true)
}

func (s *capabilityLifecycleSuite) TestBaseChangeRebuildMigratesServiceOwnedState(c *check.C) {
	ctx, project := s.project(c, "alice")
	s.launch(c, ctx, project, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	_, _, filesystem := s.runtime(c, "alice", "github-readonly")
	writeCapabilityState(c, filesystem, "migrate-through-state-hooks")
	launches := len(s.backend.LaunchOrRebuildCalls)
	requirement := capabilityRequirement("github-readonly")
	requirement.Base = "ubuntu@26.04"
	s.definition(c, project, capabilityDefinition("alpha", requirement))
	s.run(c, ctx, project, "refresh", "alpha")
	_, runtime, filesystem := s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.File.Base, check.Equals, "ubuntu@26.04")
	assertCapabilityFile(c, filesystem, capabilityServiceState, "migrate-through-state-hooks")
	assertCapabilityFile(c, filesystem, capabilityServiceBuild, "build-one")
	c.Assert(len(s.backend.LaunchOrRebuildCalls), check.Equals, launches+1)
}

func (s *capabilityLifecycleSuite) TestDeclarationRemovalPreservesOtherConsumersAndOwnRuntime(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	s.launch(c, ctxA, projectA, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	s.launch(c, ctxB, projectB, capabilityDefinition("beta", capabilityRequirement("github-readonly")))
	grant := s.grant(c, "alice", "github-readonly")
	launches := len(s.backend.LaunchOrRebuildCalls)
	s.definition(c, projectA, capabilityDefinition("alpha"))
	s.run(c, ctxA, projectA, "refresh", "alpha")
	consumer, err := s.backend.Workshop(ctxA, "alpha")
	c.Assert(err, check.IsNil)
	c.Assert(consumer.Running, check.Equals, true)
	c.Assert(consumer.File.Capabilities, check.HasLen, 0)
	c.Assert(len(s.backend.LaunchOrRebuildCalls), check.Equals, launches)
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 1)
	connections := s.connections(c)
	connectionA := serviceConnection(projectA, "alpha", "alice", "github-readonly")
	_, exists := connections[connectionA.ID()]
	c.Assert(exists, check.Equals, false)
	connectionB := serviceConnection(projectB, "beta", "alice", "github-readonly")
	_, exists = connections[connectionB.ID()]
	c.Assert(exists, check.Equals, true)
	_, exists = connections[grant.ID()]
	c.Assert(exists, check.Equals, true)
}

func (s *capabilityLifecycleSuite) TestReverseServiceConnectionSurvivesSharedRefresh(c *check.C) {
	ctx, project := s.project(c, "alice")
	s.launch(c, ctx, project, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	capctx, capability, _ := s.runtime(c, "alice", "github-readonly")
	consumer, err := s.backend.Workshop(ctx, "alpha")
	c.Assert(err, check.IsNil)
	connection := interfaces.ConnRef{
		PlugRef: sdk.PlugRef{ProjectId: sdk.CapabilityProjectID("alice"), Workshop: "github-readonly", Sdk: "github-service", Name: "callback"},
		SlotRef: sdk.SlotRef{ProjectId: project.ProjectId, Workshop: "alpha", Sdk: "consumer-tools", Name: "callback"},
	}
	s.connect(c, capctx, capability, consumer, connection)
	s.publishService(c, sdk.R(2), "build-two")
	s.run(c, ctx, project, "refresh", "alpha")
	_, connected := s.connections(c)[connection.ID()]
	c.Assert(connected, check.Equals, true)
	s.definition(c, project, capabilityDefinition("alpha"))
	s.run(c, ctx, project, "refresh", "alpha")
	_, connected = s.connections(c)[connection.ID()]
	c.Assert(connected, check.Equals, false)
}

func (s *capabilityLifecycleSuite) TestBatchCapabilityStopRollbackDoesNotStartStoppedConsumer(c *check.C) {
	ctx, project := s.project(c, "alice")
	s.definition(c, project, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	s.definition(c, project, capabilityDefinition("beta", capabilityRequirement("github-readonly")))
	s.run(c, ctx, project, "launch", "alpha", "beta")
	c.Assert(s.backend.Workshops[sdk.CapabilityProjectID("alice")], check.HasLen, 1)
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 2)
	s.run(c, ctx, project, "stop", "beta")
	s.backend.failStopProject = sdk.CapabilityProjectID("alice")
	change := s.operation(c, ctx, project, "stop", []string{"alpha", "beta"}, conflict.ChangeTransactional)
	s.settle(c, change)
	s.withState(func() {
		c.Assert(change.Err(), check.ErrorMatches, "(?s).*injected capability stop failure.*")
	})
	alpha, err := s.backend.Workshop(ctx, "alpha")
	c.Assert(err, check.IsNil)
	beta, err := s.backend.Workshop(ctx, "beta")
	c.Assert(err, check.IsNil)
	c.Assert(alpha.Running, check.Equals, true)
	c.Assert(beta.Running, check.Equals, false)
	_, capability, _ := s.runtime(c, "alice", "github-readonly")
	c.Assert(capability.Running, check.Equals, true)
	c.Assert(s.record(c, "alice", "github-readonly").Running, check.HasLen, 1)
}

func (s *capabilityLifecycleSuite) TestFailedInitialCapabilityLaunchReleasesOnlyProvisionalState(c *check.C) {
	ctx, project := s.project(c, "alice")
	s.definition(c, project, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	s.failServiceSetup = true
	change := s.operation(c, ctx, project, "launch", []string{"alpha"}, conflict.ChangeTransactional)
	s.settle(c, change)
	var records map[string]workshop.CapabilityState
	var err error
	s.withState(func() {
		c.Assert(change.Err(), check.ErrorMatches, "(?s).*injected capability setup failure.*")
		records, err = workshop.CapabilityStates(s.state)
	})
	c.Assert(err, check.IsNil)
	c.Assert(records, check.HasLen, 0)
	capctx := context.WithValue(ctx, workshop.ContextProjectId, sdk.CapabilityProjectID("alice"))
	_, err = s.backend.Workshop(capctx, "github-readonly")
	c.Assert(errors.Is(err, workshop.ErrWorkshopNotLaunched), check.Equals, true)
	_, err = s.backend.Workshop(ctx, "alpha")
	c.Assert(errors.Is(err, workshop.ErrWorkshopNotLaunched), check.Equals, true)
	c.Assert(s.connections(c), check.HasLen, 0)
	s.failServiceSetup = false
	s.run(c, ctx, project, "launch", "alpha")
	_, runtime, filesystem := s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Running, check.Equals, true)
	assertCapabilityFile(c, filesystem, capabilityServiceBuild, "build-one")
}

func (s *capabilityLifecycleSuite) TestRestartResumesSharedUpdateUsingRuntimeLocalManifest(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	s.launch(c, ctxA, projectA, capabilityDefinition("github-readonly", capabilityRequirement("github-readonly")))
	s.launch(c, ctxB, projectB, capabilityDefinition("beta", capabilityRequirement("github-readonly")))
	grant := s.grant(c, "alice", "github-readonly")
	_, _, filesystem := s.runtime(c, "alice", "github-readonly")
	writeCapabilityState(c, filesystem, "recover-in-flight-update")
	s.publishService(c, sdk.R(2), "build-two")
	change := s.operation(c, ctxA, projectA, "refresh", []string{"github-readonly"}, conflict.ChangeTransactional)
	s.advance(c, change, func(change *state.Change) bool {
		for _, task := range change.Tasks() {
			if task.Kind() == "stash-workshop" && task.Status() == state.DoneStatus {
				return true
			}
		}
		return false
	})
	s.engine.Stop()
	s.state.Lock()
	changeID := change.ID()
	encoded, err := json.Marshal(s.state)
	s.state.Unlock()
	c.Assert(err, check.IsNil)
	s.state, err = state.ReadState(nil, bytes.NewReader(encoded))
	c.Assert(err, check.IsNil)
	s.startEngine(c)
	s.state.Lock()
	change = s.state.Change(changeID)
	s.state.Unlock()
	s.settle(c, change)
	s.withState(func() { c.Assert(change.Err(), check.IsNil) })
	_, runtime, filesystem := s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Running, check.Equals, true)
	c.Assert(runtime.Sdks["github-service"].Revision, check.Equals, sdk.R(2))
	assertCapabilityFile(c, filesystem, capabilityServiceBuild, "build-two")
	assertCapabilityFile(c, filesystem, capabilityServiceState, "recover-in-flight-update")
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 2)
	connections := s.connections(c)
	for _, connection := range []interfaces.ConnRef{grant, serviceConnection(projectA, "github-readonly", "alice", "github-readonly"), serviceConnection(projectB, "beta", "alice", "github-readonly")} {
		_, connected := connections[connection.ID()]
		c.Assert(connected, check.Equals, true)
	}
}

func (s *capabilityLifecycleSuite) TestRemovingPausedSharedRefreshAbortsAndRequiresRecoveryBeforeRetry(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	s.launch(c, ctxA, projectA, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	s.launch(c, ctxB, projectB, capabilityDefinition("beta", capabilityRequirement("github-readonly")))
	_, _, filesystem := s.runtime(c, "alice", "github-readonly")
	writeCapabilityState(c, filesystem, "restore-before-remove")
	s.publishService(c, sdk.R(2), "build-two")
	change := s.operation(c, ctxA, projectA, "refresh", []string{"alpha"}, conflict.ChangeWaitOnError)
	s.advance(c, change, func(change *state.Change) bool {
		for _, task := range change.Tasks() {
			if task.Kind() == "stash-workshop" && task.Status() == state.DoneStatus {
				return true
			}
		}
		return false
	})
	// Exercise recovery of a persisted paused transaction after shared effects
	// have already happened, without weakening normal transactional failures.
	s.withState(func() {
		for _, task := range change.Tasks() {
			if task.Kind() == "uninstall-sdk" && task.Status() == state.DoStatus {
				task.SetToWait(state.DoingStatus)
				break
			}
		}
		c.Assert(change.Status(), check.Equals, state.WaitStatus)
		_, _, _, err := s.manager.RemoveManifests(ctxA, projectA.ProjectId, []string{"alpha"})
		var conflictError *conflict.ChangeConflictError
		c.Assert(errors.As(err, &conflictError), check.Equals, true)
	})
	s.settle(c, change)
	_, runtime, filesystem := s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Running, check.Equals, true)
	c.Assert(runtime.Sdks["github-service"].Revision, check.Equals, sdk.R(1))
	assertCapabilityFile(c, filesystem, capabilityServiceState, "restore-before-remove")
	s.run(c, ctxA, projectA, "remove", "alpha")
	_, runtime, _ = s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Running, check.Equals, true)
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 1)
	connection := serviceConnection(projectB, "beta", "alice", "github-readonly")
	_, connected := s.connections(c)[connection.ID()]
	c.Assert(connected, check.Equals, true)
}

func (s *capabilityLifecycleSuite) TestOrdinaryWaitOnErrorKeepsExistingPauseBehavior(c *check.C) {
	ctx, project := s.project(c, "alice")
	s.definition(c, project, capabilityDefinition("broken"))
	s.failConsumer = "broken"
	change := s.operation(c, ctx, project, "launch", []string{"broken"}, conflict.ChangeWaitOnError)
	s.advance(c, change, func(change *state.Change) bool { return change.Status() == state.WaitStatus })
	consumer, err := s.backend.Workshop(ctx, "broken")
	c.Assert(err, check.IsNil)
	c.Assert(consumer.Running, check.Equals, true)
	s.withState(func() {
		c.Assert(slices.ContainsFunc(s.state.AllWarnings(), func(warning *state.Warning) bool {
			return strings.Contains(warning.String(), "Capability reconciliation is always transactional")
		}), check.Equals, false)
		_, err = conflict.ResumeAfterWait(s.state, s.manager.FormatRevision(), "broken", project.ProjectId, conflict.ChangeAbort, "launch")
	})
	c.Assert(err, check.IsNil)
	s.settle(c, change)
	_, err = s.backend.Workshop(ctx, "broken")
	c.Assert(errors.Is(err, workshop.ErrWorkshopNotLaunched), check.Equals, true)
}

func (s *capabilityLifecycleSuite) TestFailedSelectorChangeRestoresPreviousManualGrant(c *check.C) {
	ctx, project := s.project(c, "alice")
	s.launch(c, ctx, project, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	grant := s.grant(c, "alice", "github-readonly")
	_, _, filesystem := s.runtime(c, "alice", "github-readonly")
	writeCapabilityState(c, filesystem, "state-with-original-grant")
	requirement := capabilityRequirement("github-readonly")
	requirement.Sdks[1].Slots["github-token"].(map[string]any)["attributes"] = map[string]any{"account": "unapplied-selector"}
	s.definition(c, project, capabilityDefinition("alpha", requirement))
	s.failServiceSetup = true
	change := s.operation(c, ctx, project, "refresh", []string{"alpha"}, conflict.ChangeTransactional)
	s.settle(c, change)
	s.withState(func() { c.Assert(change.Err(), check.ErrorMatches, "(?s).*injected capability setup failure.*") })
	_, runtime, filesystem := s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Running, check.Equals, true)
	assertCapabilityFile(c, filesystem, capabilityServiceState, "state-with-original-grant")
	systemIndex := slices.IndexFunc(runtime.File.Sdks, func(record workshop.SdkRecord) bool { return record.Name == "system" })
	c.Assert(systemIndex >= 0, check.Equals, true)
	selector := runtime.File.Sdks[systemIndex].Slots["github-token"].(map[string]any)["attributes"].(map[string]any)
	c.Assert(selector["account"], check.Equals, "readonly")
	_, connected := s.connections(c)[grant.ID()]
	c.Assert(connected, check.Equals, true)
}

func (s *capabilityLifecycleSuite) TestUnappliedEditsDoNotChangeDeclaredReferences(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	s.launch(c, ctxA, projectA, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	s.definition(c, projectA, capabilityDefinition("alpha", capabilityRequirement("github-admin")))
	s.launch(c, ctxB, projectB, capabilityDefinition("beta", capabilityRequirement("github-readonly")))
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 2)
	c.Assert(s.backend.Workshops[sdk.CapabilityProjectID("alice")], check.HasLen, 1)
	s.run(c, ctxA, projectA, "stop", "alpha")
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 2)
	s.run(c, ctxA, projectA, "remove", "alpha")
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 1)
	c.Assert(s.backend.Workshops[sdk.CapabilityProjectID("alice")], check.HasLen, 1)
}

func (s *capabilityLifecycleSuite) TestSelectingEveryConsumerCannotReconfigureSharedRecipe(c *check.C) {
	ctx, project := s.project(c, "alice")
	for _, name := range []string{"alpha", "beta"} {
		s.definition(c, project, capabilityDefinition(name, capabilityRequirement("github-readonly")))
	}
	s.run(c, ctx, project, "launch", "alpha", "beta")
	grant := s.grant(c, "alice", "github-readonly")
	previous := s.record(c, "alice", "github-readonly")
	_, _, filesystem := s.runtime(c, "alice", "github-readonly")
	writeCapabilityState(c, filesystem, "shared-recipe-must-not-change")
	requirement := capabilityRequirement("github-readonly")
	requirement.Sdks[1].Slots["github-token"].(map[string]any)["attributes"] = map[string]any{"account": "changed-for-both"}
	for _, name := range []string{"alpha", "beta"} {
		s.definition(c, project, capabilityDefinition(name, requirement))
	}
	s.withState(func() {
		before := s.state.TaskCount()
		_, _, err := s.manager.RefreshManifests(ctx, project, []string{"alpha", "beta"}, conflict.RefreshUpdate)
		c.Assert(err, check.NotNil)
		c.Assert(strings.Contains(err.Error(), "github-readonly"), check.Equals, true)
		c.Assert(s.state.TaskCount(), check.Equals, before)
	})
	_, runtime, filesystem := s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Running, check.Equals, true)
	c.Assert(runtime.Sdks["github-service"].Revision, check.Equals, sdk.R(1))
	assertCapabilityFile(c, filesystem, capabilityServiceState, "shared-recipe-must-not-change")
	c.Assert(s.record(c, "alice", "github-readonly").Recipe, check.Equals, previous.Recipe)
	_, connected := s.connections(c)[grant.ID()]
	c.Assert(connected, check.Equals, true)
	for _, name := range []string{"alpha", "beta"} {
		s.definition(c, project, capabilityDefinition(name, capabilityRequirement("github-readonly")))
	}
	s.publishService(c, sdk.R(2), "shared-update-same-recipe")
	s.run(c, ctx, project, "refresh", "alpha", "beta")
	_, runtime, filesystem = s.runtime(c, "alice", "github-readonly")
	c.Assert(runtime.Sdks["github-service"].Revision, check.Equals, sdk.R(2))
	assertCapabilityFile(c, filesystem, capabilityServiceBuild, "shared-update-same-recipe")
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 2)
	c.Assert(s.record(c, "alice", "github-readonly").Recipe, check.Equals, previous.Recipe)
}

func (s *capabilityLifecycleSuite) TestCapabilityServiceLinksReconcileWithoutConsumerRebuild(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	requirement := capabilityRequirement("github-readonly")
	requirement.Sdks[0].Slots = map[string]any{"other-api": map[string]any{"interface": "tunnel", "endpoint": 8081}}
	file := capabilityDefinition("alpha", requirement)
	file.Connections = nil
	s.launch(c, ctxA, projectA, file)
	s.launch(c, ctxB, projectB, capabilityDefinition("beta", requirement))
	grant := s.grant(c, "alice", "github-readonly")
	_, _, capabilityFS := s.runtime(c, "alice", "github-readonly")
	writeCapabilityState(c, capabilityFS, "service-state-during-link-edits")
	consumerFS, err := s.backend.WorkshopFs(ctxA, "alpha")
	c.Assert(err, check.IsNil)
	c.Assert(consumerFS.WriteFile("/consumer-state", []byte("no-rootfs-replacement"), 0o600), check.IsNil)
	launches := len(s.backend.LaunchOrRebuildCalls)
	connectionA := serviceConnection(projectA, "alpha", "alice", "github-readonly")
	connectionB := serviceConnection(projectB, "beta", "alice", "github-readonly")
	_, connected := s.connections(c)[connectionA.ID()]
	c.Assert(connected, check.Equals, false)
	file = capabilityDefinition("alpha", requirement)
	s.definition(c, projectA, file)
	s.run(c, ctxA, projectA, "refresh", "alpha")
	_, connected = s.connections(c)[connectionA.ID()]
	c.Assert(connected, check.Equals, true)
	file.Connections[0].SlotRef.Name = "other-api"
	file.Connections = append(file.Connections, workshop.Connection{
		PlugRef: workshop.PlugRef{Capability: "github-readonly", Sdk: "github-service", Name: "callback"},
		SlotRef: workshop.PlugRef{Sdk: "consumer-tools", Name: "callback"},
	})
	s.definition(c, projectA, file)
	s.run(c, ctxA, projectA, "refresh", "alpha")
	connections := s.connections(c)
	_, connected = connections[connectionA.ID()]
	c.Assert(connected, check.Equals, false)
	other := connectionA
	other.SlotRef.Name = "other-api"
	_, connected = connections[other.ID()]
	c.Assert(connected, check.Equals, true)
	reverse := interfaces.ConnRef{
		PlugRef: sdk.PlugRef{ProjectId: sdk.CapabilityProjectID("alice"), Workshop: "github-readonly", Sdk: "github-service", Name: "callback"},
		SlotRef: sdk.SlotRef{ProjectId: projectA.ProjectId, Workshop: "alpha", Sdk: "consumer-tools", Name: "callback"},
	}
	_, connected = connections[reverse.ID()]
	c.Assert(connected, check.Equals, true)
	file.Connections = nil
	s.definition(c, projectA, file)
	s.run(c, ctxA, projectA, "refresh", "alpha")
	connections = s.connections(c)
	for _, connection := range []interfaces.ConnRef{connectionA, other, reverse} {
		_, connected := connections[connection.ID()]
		c.Assert(connected, check.Equals, false)
	}
	for _, connection := range []interfaces.ConnRef{grant, connectionB} {
		_, connected := connections[connection.ID()]
		c.Assert(connected, check.Equals, true)
	}
	consumer, err := s.backend.Workshop(ctxA, "alpha")
	c.Assert(err, check.IsNil)
	c.Assert(consumer.Running, check.Equals, true)
	c.Assert(consumer.File.Capabilities, check.HasLen, 1)
	c.Assert(consumer.File.Connections, check.HasLen, 0)
	consumerFS, err = s.backend.WorkshopFs(ctxA, "alpha")
	c.Assert(err, check.IsNil)
	assertCapabilityFile(c, consumerFS, "/consumer-state", "no-rootfs-replacement")
	_, capability, capabilityFS := s.runtime(c, "alice", "github-readonly")
	c.Assert(capability.Running, check.Equals, true)
	assertCapabilityFile(c, capabilityFS, capabilityServiceState, "service-state-during-link-edits")
	c.Assert(len(s.backend.LaunchOrRebuildCalls), check.Equals, launches)
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 2)
}

func (s *capabilityLifecycleSuite) TestInvalidCapabilityServiceLinkRestoresAppliedDefinitionAndConnections(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	requirement := capabilityRequirement("github-readonly")
	s.launch(c, ctxA, projectA, capabilityDefinition("alpha", requirement))
	s.launch(c, ctxB, projectB, capabilityDefinition("beta", requirement))
	grant := s.grant(c, "alice", "github-readonly")
	launches := len(s.backend.LaunchOrRebuildCalls)
	file := capabilityDefinition("alpha", requirement)
	file.Connections[0].SlotRef.Name = "missing-api"
	s.definition(c, projectA, file)
	change := s.operation(c, ctxA, projectA, "refresh", []string{"alpha"}, conflict.ChangeTransactional)
	s.settle(c, change)
	s.withState(func() { c.Assert(change.Err(), check.NotNil) })
	consumer, err := s.backend.Workshop(ctxA, "alpha")
	c.Assert(err, check.IsNil)
	c.Assert(consumer.Running, check.Equals, true)
	c.Assert(consumer.File.Connections, check.HasLen, 1)
	c.Assert(consumer.File.Connections[0].SlotRef.Name, check.Equals, "api")
	connections := s.connections(c)
	for _, connection := range []interfaces.ConnRef{grant, serviceConnection(projectA, "alpha", "alice", "github-readonly"), serviceConnection(projectB, "beta", "alice", "github-readonly")} {
		_, connected := connections[connection.ID()]
		c.Assert(connected, check.Equals, true)
	}
	c.Assert(s.record(c, "alice", "github-readonly").Declared, check.HasLen, 2)
	c.Assert(s.record(c, "alice", "github-readonly").Running, check.HasLen, 2)
	c.Assert(len(s.backend.LaunchOrRebuildCalls), check.Equals, launches)
}

func (s *capabilityLifecycleSuite) TestRemovingLastRunningRequirementStopsRetainedCapability(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	s.launch(c, ctxA, projectA, capabilityDefinition("alpha", capabilityRequirement("github-readonly")))
	s.launch(c, ctxB, projectB, capabilityDefinition("beta", capabilityRequirement("github-readonly")))
	s.run(c, ctxB, projectB, "stop", "beta")
	_, _, filesystem := s.runtime(c, "alice", "github-readonly")
	writeCapabilityState(c, filesystem, "retained-for-stopped-consumer")
	launches := len(s.backend.LaunchOrRebuildCalls)
	s.definition(c, projectA, capabilityDefinition("alpha"))
	s.run(c, ctxA, projectA, "refresh", "alpha")
	_, capability, filesystem := s.runtime(c, "alice", "github-readonly")
	c.Assert(capability.Running, check.Equals, false)
	assertCapabilityFile(c, filesystem, capabilityServiceState, "retained-for-stopped-consumer")
	record := s.record(c, "alice", "github-readonly")
	c.Assert(record.Declared, check.HasLen, 1)
	c.Assert(record.Running, check.HasLen, 0)
	consumer, err := s.backend.Workshop(ctxA, "alpha")
	c.Assert(err, check.IsNil)
	c.Assert(consumer.Running, check.Equals, true)
	c.Assert(consumer.File.Capabilities, check.HasLen, 0)
	c.Assert(len(s.backend.LaunchOrRebuildCalls), check.Equals, launches)
}

func (s *capabilityLifecycleSuite) TestConsumerSDKRefreshAlsoReleasesRemovedServiceLink(c *check.C) {
	ctxA, projectA := s.project(c, "alice")
	ctxB, projectB := s.project(c, "alice")
	requirement := capabilityRequirement("github-readonly")
	s.launch(c, ctxA, projectA, capabilityDefinition("alpha", requirement))
	s.launch(c, ctxB, projectB, capabilityDefinition("beta", requirement))
	grant := s.grant(c, "alice", "github-readonly")
	consumerMeta := capabilitySDKMeta("consumer-tools", sdk.R(2), capabilityConsumerYAML, "consumer-two")
	s.importSDK(c, consumerMeta, "consumer-two")
	s.storeMetas[consumerMeta.Name] = consumerMeta
	s.store.SetResolveCallback(sdk.FakeResolve(s.storeMetas))
	file := capabilityDefinition("alpha", requirement)
	file.Connections = nil
	s.definition(c, projectA, file)
	s.run(c, ctxA, projectA, "refresh", "alpha")
	alpha, err := s.backend.Workshop(ctxA, "alpha")
	c.Assert(err, check.IsNil)
	c.Assert(alpha.Running, check.Equals, true)
	c.Assert(alpha.Sdks["consumer-tools"].Revision, check.Equals, sdk.R(2))
	c.Assert(alpha.File.Connections, check.HasLen, 0)
	beta, err := s.backend.Workshop(ctxB, "beta")
	c.Assert(err, check.IsNil)
	c.Assert(beta.Running, check.Equals, true)
	c.Assert(beta.Sdks["consumer-tools"].Revision, check.Equals, sdk.R(1))
	connections := s.connections(c)
	connectionA := serviceConnection(projectA, "alpha", "alice", "github-readonly")
	_, connected := connections[connectionA.ID()]
	c.Assert(connected, check.Equals, false)
	for _, connection := range []interfaces.ConnRef{grant, serviceConnection(projectB, "beta", "alice", "github-readonly")} {
		_, connected := connections[connection.ID()]
		c.Assert(connected, check.Equals, true)
	}
}
