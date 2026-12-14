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

package workshop

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/yamlutil"
)

const MAX_WORKSHOP_NAME_LENGTH = 40

var (
	SupportedBases    = sdk.AllowedBases
	SupportedRuntimes = []string{"lxd-container", "lxd-vm"}

	workshopName = regexp.MustCompile(`^[a-z](?:-?[a-z0-9])*$`)
	actionName   = workshopName
	byteSize     = regexp.MustCompile(`^[1-9][0-9]*(?:|k|M|G|T|P|E|Ki|Mi|Gi|Ti|Pi|Ei)B$`)

	Directory = ".workshop"
	Filenames = []string{"workshop.yaml", ".workshop.yaml"}
)

func filename(name string) string {
	return fmt.Sprintf("%s.yaml", name)
}

func Filepath(project, name string) string {
	return filepath.Join(project, Directory, filename(name))
}

func ProjectSdkPath(project, name string) string {
	return filepath.Join(project, Directory, name)
}

type PlugOrBind struct {
	Bind *PlugRef
	Plug any
}

func (p *PlugOrBind) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.MappingNode {
		p.Bind = nil
		return value.Decode(&p.Plug)
	}

	var plug struct {
		Bind       *PlugRef       `yaml:"bind"`
		Attributes map[string]any `yaml:",inline"`
	}
	if err := value.Decode(&plug); err != nil {
		return err
	}

	if plug.Bind == nil {
		*p = PlugOrBind{Plug: plug.Attributes}
		return nil
	}

	if len(plug.Attributes) > 0 {
		return fmt.Errorf("plug is bound to %q and must not define other attributes", plug.Bind.String())
	}
	*p = PlugOrBind{Bind: plug.Bind}
	return nil
}

func (p PlugOrBind) MarshalYAML() (any, error) {
	if p.Bind == nil {
		return p.Plug, nil
	}

	if p.Plug != nil {
		return nil, fmt.Errorf("plug is bound to %q and must not define other attributes", p.Bind.String())
	}

	bind, err := p.Bind.MarshalYAML()
	if err != nil {
		return nil, err
	}
	return map[string]any{"bind": bind}, nil
}

type PlugRef struct {
	Capability string
	Sdk        string
	Name       string
}

func (p PlugRef) String() string {
	if p.Capability != "" {
		return fmt.Sprintf("capability/%s/%s:%s", p.Capability, p.Sdk, p.Name)
	}
	return fmt.Sprintf("%s:%s", p.Sdk, p.Name)
}

type SlotRef = PlugRef

func (b *PlugRef) UnmarshalYAML(value *yaml.Node) error {
	var refStr string
	if err := value.Decode(&refStr); err != nil {
		return err
	}

	parts := strings.Split(refStr, ":")
	if len(parts) != 2 {
		return fmt.Errorf("%q is not a valid plug or slot reference (use <sdk>:<plug or slot>)", refStr)
	}

	var capability string
	if strings.HasPrefix(parts[0], "capability/") {
		path := strings.Split(parts[0], "/")
		if len(path) != 3 || path[2] == "" {
			return fmt.Errorf("%q is not a valid plug or slot reference (use capability/<name>/<sdk>:<plug or slot>)", refStr)
		}
		if err := validateCapabilityName(path[1]); err != nil {
			return fmt.Errorf("%q is not a valid plug or slot reference: %w", refStr, err)
		}
		if err := sdk.ValidatePlugName(parts[1]); err != nil {
			return fmt.Errorf("%q is not a valid plug or slot reference: invalid endpoint name %q", refStr, parts[1])
		}
		capability, parts[0] = path[1], path[2]
	} else if parts[0] == "" {
		parts[0] = sdk.System.String()
	}
	if err := sdk.ValidateName(parts[0]); err != nil {
		return fmt.Errorf("%q is not a valid plug or slot reference: %w", refStr, err)
	}

	*b = PlugRef{Capability: capability, Sdk: parts[0], Name: parts[1]}
	return nil
}

func (b PlugRef) MarshalYAML() (any, error) {
	return b.String(), nil
}

type SdkRecord struct {
	Name    string                `yaml:"name"`
	Channel string                `yaml:"channel,omitempty"`
	Source  sdk.Source            `yaml:"source,omitempty"`
	Plugs   map[string]PlugOrBind `yaml:"plugs,omitempty"`
	Slots   map[string]any        `yaml:"slots,omitempty"`
}

func (s SdkRecord) MarshalYAML() (any, error) {
	switch s.Source {
	case sdk.TrySource:
		s.Name = fmt.Sprintf("try-%s", s.Name)
	case sdk.ProjectSource:
		s.Name = fmt.Sprintf("project-%s", s.Name)
	}
	s.Source = 0

	type record SdkRecord
	return (*record)(&s), nil
}

func (s *SdkRecord) UnmarshalYAML(value *yaml.Node) error {
	// Omit Source field so it counts as an "unknown field." Apart from that,
	// keep this in sync with SdkRecord.
	var record struct {
		Name    string                `yaml:"name"`
		Channel string                `yaml:"channel,omitempty"`
		Plugs   map[string]PlugOrBind `yaml:"plugs,omitempty"`
		Slots   map[string]any        `yaml:"slots,omitempty"`
	}
	if err := yamlutil.UnmarshalStrict(&record, value); err != nil {
		context := "workshop definition YAML: SDK"
		if record.Name != "" {
			context = fmt.Sprintf("%q SDK", record.Name)
		}
		return yamlutil.AttachContext(context, err)
	}

	name, source, err := ParseSdkName(record.Name)
	if err != nil {
		return err
	}

	*s = SdkRecord{
		Name:    name,
		Channel: record.Channel,
		Source:  source,
		Plugs:   record.Plugs,
		Slots:   record.Slots,
	}
	return nil
}

func ParseSdkName(name string) (string, sdk.Source, error) {
	if sdk.IsSystem(name) {
		return name, sdk.SystemSource, nil
	}

	if sdk.IsSketch(name) {
		return name, sdk.SketchSource, nil
	}

	suffix, found := strings.CutPrefix(name, "try-")
	if found {
		if sdk.IsSystem(suffix) || sdk.IsSketch(suffix) {
			return "", sdk.StoreSource, fmt.Errorf("%q is a reserved SDK name", suffix)
		}
		return suffix, sdk.TrySource, nil
	}

	suffix, found = strings.CutPrefix(name, "project-")
	if found {
		if sdk.IsSystem(suffix) || sdk.IsSketch(suffix) {
			return "", sdk.StoreSource, fmt.Errorf("%q is a reserved SDK name", suffix)
		}
		return suffix, sdk.ProjectSource, nil
	}

	return name, sdk.StoreSource, nil
}

type Connection struct {
	PlugRef PlugRef `yaml:"plug"`
	SlotRef SlotRef `yaml:"slot"`
}

func (c *Connection) UnmarshalYAML(value *yaml.Node) error {
	// Use distinct type to avoid infinite recursion.
	type connection Connection
	err := yamlutil.UnmarshalStrict((*connection)(c), value)
	return yamlutil.AttachContext("workshop definition YAML: connections entry", err)
}

type Action string

type Runtime int

const (
	RuntimeLXDContainer Runtime = iota
	RuntimeLXDVM
)

func (r Runtime) MarshalText() ([]byte, error) {
	switch r {
	case RuntimeLXDContainer:
		return []byte("lxd-container"), nil
	case RuntimeLXDVM:
		return []byte("lxd-vm"), nil
	default:
		return nil, fmt.Errorf("invalid runtime: %v", int(r))
	}
}

func (r *Runtime) UnmarshalText(text []byte) error {
	switch string(text) {
	case "lxd-container":
		*r = RuntimeLXDContainer
	case "lxd-vm":
		*r = RuntimeLXDVM
	default:
		return fmt.Errorf("invalid runtime %q; valid runtimes: %s", string(text), strings.Join(SupportedRuntimes, ", "))
	}
	return nil
}

type File struct {
	Name         string                  `yaml:"name"`
	Base         string                  `yaml:"base"`
	Runtime      Runtime                 `yaml:"runtime,omitempty"`
	CPUs         int                     `yaml:"cpus,omitempty"`
	Memory       string                  `yaml:"memory,omitempty"`
	Disk         string                  `yaml:"disk,omitempty"`
	Sdks         []SdkRecord             `yaml:"sdks,omitempty"`
	Capabilities []CapabilityRequirement `yaml:"capabilities,omitempty"`
	Connections  []Connection            `yaml:"connections,omitempty"`
	Actions      map[string]Action       `yaml:"actions,omitempty"`
}

func (f *File) UnmarshalYAML(value *yaml.Node) error {
	// Use distinct type to avoid infinite recursion.
	type file File
	err := yamlutil.UnmarshalStrict((*file)(f), value)
	return yamlutil.AttachContext("workshop definition YAML", err)
}

func (a Action) String() string {
	// Trim newlines, then append a newline for multi-line scripts.
	script := strings.Trim(string(a), "\n")
	if strings.ContainsRune(script, '\n') {
		script += "\n"
	}
	return script
}

func (a Action) MarshalYAML() (any, error) {
	node := &yaml.Node{}
	err := node.Encode(a.String())
	return node, err
}

func (a *Action) UnmarshalYAML(value *yaml.Node) error {
	var script string
	if err := value.Decode(&script); err != nil {
		return err
	}

	// Scripts should have trailing newlines,
	// but YAML one-liners don't.
	if !strings.HasSuffix(script, "\n") {
		script += "\n"
	}

	// Adjust line numbers to improve error messages.
	// Only accurate for literals (|) and one-liners.
	if (value.Kind & yaml.ScalarNode) != 0 {
		line := value.Line
		if (value.Style & (yaml.LiteralStyle | yaml.FoldedStyle)) != 0 {
			line += 1
		}
		if line > 1 {
			script = strings.Repeat("\n", line-1) + script
		}
	}

	*a = Action(script)
	return nil
}

// ValidateFile validates a workshop File struct.
func ValidateFile(file *File) error {
	if !workshopName.MatchString(file.Name) {
		return fmt.Errorf("a workshop's name must: (1) start with a letter, (2) only include digits, lowercase letters, and hyphens joining them")
	}
	if len(file.Name) > MAX_WORKSHOP_NAME_LENGTH {
		return fmt.Errorf("workshop name %q too long", file.Name)
	}

	if !slices.Contains(SupportedBases, file.Base) {
		return fmt.Errorf("base %q not supported", file.Base)
	}

	if err := validateCPUs(file.CPUs); err != nil {
		return err
	}
	if err := validateMemory(file.Memory); err != nil {
		return err
	}
	if err := validateDisk(file.Disk); err != nil {
		return err
	}

	if err := validateSdks(file.Sdks); err != nil {
		return err
	}

	if err := validateCapabilities(file.Capabilities); err != nil {
		return err
	}

	if err := validateBinding(file.Sdks); err != nil {
		return err
	}

	if err := validateConnections(file); err != nil {
		return err
	}

	if err := validateActions(file); err != nil {
		return err
	}

	return nil
}

func readWorkshop(path string) (*File, error) {
	var err error
	var file File

	buf, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("workshop definition %q not found", path)
		}
		return nil, err
	}
	if err = yaml.Unmarshal(buf, &file); err != nil {
		return nil, err
	}

	if err := ValidateFile(&file); err != nil {
		return nil, err
	}

	return &file, nil
}

func validateCPUs(cpus int) error {
	if cpus < 0 {
		return fmt.Errorf("invalid CPU count %d: must be a positive integer", cpus)
	}
	return nil
}

func validateMemory(memory string) error {
	if memory == "" {
		return nil
	}
	if !byteSize.MatchString(memory) {
		return fmt.Errorf("invalid memory size %q: must be a positive integer followed by a unit, e.g. 8GiB", memory)
	}
	return nil
}

func validateDisk(disk string) error {
	if disk == "" {
		return nil
	}
	if !byteSize.MatchString(disk) {
		return fmt.Errorf("invalid disk size %q: must be a positive integer followed by a unit, e.g. 20GiB", disk)
	}
	return nil
}

func validateSdks(sdks []SdkRecord) error {
	seen := map[string]bool{}
	for _, s := range sdks {
		if err := sdk.ValidateName(s.Name); err != nil {
			return err
		}

		if _, ok := seen[s.Name]; ok {
			return fmt.Errorf("%q SDK must only be included once", s.Name)
		}
		seen[s.Name] = true

		if s.Channel != "" {
			if _, err := sdk.ParseChannel(s.Channel); err != nil {
				return fmt.Errorf("%q SDK: %w", s.Name, err)
			}
		}
	}
	return nil
}

func validateBinding(sdks []SdkRecord) error {
	// All bindings must refer to the existing SDKs and meet the name validity
	// checks (at this stage). Later, when SDK metadata will be received, the
	// plugs must be checked again (e.g. ensure all those plugs actually exist).
	masters := make(map[PlugRef][]PlugRef)
	slaves := make(map[PlugRef]PlugRef)
	for _, s := range sdks {
		for name, p := range s.Plugs {
			if p.Bind == nil {
				continue
			}
			mr := *p.Bind
			if mr.Capability != "" {
				return fmt.Errorf("cannot bind plug %q across capability runtimes", mr.String())
			}
			sl := PlugRef{Sdk: s.Name, Name: name}
			masters[mr] = append(masters[mr], sl)
			slaves[sl] = mr

			if sdk.IsSystem(sl.Sdk) {
				return fmt.Errorf("cannot bind system SDK plug %q", sl.String())
			}
			if sdk.IsSystem(mr.Sdk) {
				return fmt.Errorf("cannot bind to system SDK plug %q", mr.String())
			}
			if !IsImplicitSdk(p.Bind.Sdk) && !slices.ContainsFunc(sdks, func(sr SdkRecord) bool { return p.Bind.Sdk == sr.Name }) {
				return fmt.Errorf("cannot bind plug %q: SDK %q not found", p.Bind.String(), p.Bind.Sdk)
			}
			if mr == sl {
				return fmt.Errorf(`cannot bind plug %q to itself`, p.Bind.String())
			}
		}
	}

	// Ensure that there are no "multi-level" binds, e.g. s1 bind to m1 bind to m2.
	slaveKeysOrdered := slices.Collect(maps.Keys(slaves))
	slices.SortFunc(slaveKeysOrdered, func(a, b PlugRef) int {
		c := cmp.Compare(a.Sdk, b.Sdk)
		if c == 0 {
			return cmp.Compare(a.Name, b.Name)
		}
		return c
	})
	for _, sl := range slaveKeysOrdered {
		m := slaves[sl]
		if _, ok := masters[sl]; ok {
			return fmt.Errorf(`cannot bind %q to %q: plug %q is already bound`, sl.String(), m.String(), sl.String())
		}
	}
	return nil
}

func isBound(plug PlugRef, sdks []SdkRecord) bool {
	return slices.ContainsFunc(sdks, func(s SdkRecord) bool {
		if s.Name != plug.Sdk {
			return false
		}

		p, ok := s.Plugs[plug.Name]
		return ok && p.Bind != nil
	})
}

func validateConnections(wfile *File) error {
	for _, conn := range wfile.Connections {
		for i, ref := range [2]PlugRef{conn.PlugRef, conn.SlotRef} {
			sdks, err := connectionSdks(wfile, ref)
			if err != nil {
				return fmt.Errorf("cannot connect plug %q to slot %q: %w", conn.PlugRef.String(), conn.SlotRef.String(), err)
			}

			implicit := IsImplicitSdk(ref.Sdk)
			owner, name := "workshop", wfile.Name
			if ref.Capability != "" {
				implicit = sdk.IsSystem(ref.Sdk)
				owner, name = "capability", ref.Capability
			}
			if !implicit && !slices.ContainsFunc(sdks, func(r SdkRecord) bool { return r.Name == ref.Sdk }) {
				return fmt.Errorf("cannot connect plug %q to slot %q: %s %q has no SDK named %q",
					conn.PlugRef.String(), conn.SlotRef.String(), owner, name, ref.Sdk)
			}
			if i == 0 && isBound(ref, sdks) {
				return fmt.Errorf("cannot connect plug %q to slot %q: plug is bound", conn.PlugRef.String(), conn.SlotRef.String())
			}
		}
		if conn.PlugRef.Capability != "" && conn.SlotRef.Capability != "" {
			return fmt.Errorf("cannot connect plug %q to slot %q: capability connections must include the consuming workshop",
				conn.PlugRef.String(), conn.SlotRef.String())
		}
	}
	return nil
}

func connectionSdks(file *File, ref PlugRef) ([]SdkRecord, error) {
	if ref.Capability == "" {
		return file.Sdks, nil
	}
	for _, capability := range file.Capabilities {
		if capability.Name == ref.Capability {
			return capability.Sdks, nil
		}
	}
	return nil, fmt.Errorf("workshop %q has no capability named %q", file.Name, ref.Capability)
}

func validateActions(wfile *File) error {
	for name := range wfile.Actions {
		if !actionName.MatchString(name) {
			return fmt.Errorf("action name %q must: (1) start with a letter, (2) only include digits, lowercase letters, and hyphens joining them", name)
		}
	}
	return nil
}

// IsImplicitSdk checks whether the given SDK is installed
// regardless of whether it appears in the workshop file.
func IsImplicitSdk(name string) bool {
	return sdk.IsSystem(name) || sdk.IsSketch(name)
}

// IsProjectSdk checks whether the given SDK is defined
// in the project directory.
func IsProjectSdk(name string) bool {
	return strings.HasPrefix(name, "project-")
}
