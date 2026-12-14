package client

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/canonical/workshop/internal/osutil"
	"github.com/canonical/workshop/internal/workshop"
)

// RoundTripperFunc adapts a function to an [http.RoundTripper].
type RoundTripperFunc func(*http.Request) (*http.Response, error)

// RoundTripperWrapper decorates an [http.RoundTripper].
type RoundTripperWrapper func(http.RoundTripper) http.RoundTripper

// workshopInstanceIDHeader identifies the Workshop instance in API requests.
const workshopInstanceIDHeader = "workshop-instance-id"

// NewWorkshopInstanceIDRoundTripper returns a wrapper that sends the workshop
// instance identifier and, inside capabilities, their runtime authentication
// material. It writes a warning when the instance identifier is not found.
// Warnings are written sequentially, so warnings need not be concurrency-safe.
func NewWorkshopInstanceIDRoundTripper(warnings io.Writer) RoundTripperWrapper {
	return newWorkshopInstanceIDRoundTripper(osutil.WorkshopInstanceID, func() ([]byte, error) {
		file, err := os.Open(workshop.CapabilityRuntimeTokenGuestPath)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		return workshop.ReadCapabilityRuntimeToken(file)
	}, warnings)
}

// newWorkshopInstanceIDRoundTripper returns a wrapper that gets its instance
// identifier from readWorkshopInstanceID.
func newWorkshopInstanceIDRoundTripper(
	readWorkshopInstanceID func() (string, error),
	readCapabilityToken func() ([]byte, error),
	warnings io.Writer,
) RoundTripperWrapper {
	instanceID, err := readWorkshopInstanceID()
	if errors.Is(err, osutil.ErrorWorkshopInstanceIDNotFound) {
		fmt.Fprintf(
			warnings,
			"warning: cannot read workshop instance ID: %v; ",
			err,
		)
		return func(next http.RoundTripper) http.RoundTripper {
			return next
		}
	} else if err != nil {
		instanceIDError := fmt.Errorf("cannot read workshop instance ID: %w", err)
		return func(http.RoundTripper) http.RoundTripper {
			return RoundTripperFunc(func(*http.Request) (*http.Response, error) {
				return nil, instanceIDError
			})
		}
	}
	var token []byte
	if readCapabilityToken != nil {
		token, err = readCapabilityToken()
		if os.IsNotExist(err) {
			token, err = nil, nil
		} else if err != nil {
			err = fmt.Errorf("cannot read capability runtime authentication file: %w", err)
		} else {
			valid := len(token) == 43
			for _, c := range token {
				if !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') && !(c >= '0' && c <= '9') && c != '-' && c != '_' {
					valid = false
					break
				}
			}
			if !valid {
				err = errors.New("invalid capability runtime authentication file")
			}
		}
		if err != nil {
			return func(http.RoundTripper) http.RoundTripper {
				return RoundTripperFunc(func(*http.Request) (*http.Response, error) {
					return nil, err
				})
			}
		}
	}

	authToken := string(token)
	return func(next http.RoundTripper) http.RoundTripper {
		return RoundTripperFunc(func(req *http.Request) (*http.Response, error) {
			req = req.Clone(req.Context())
			req.Header.Set(workshopInstanceIDHeader, instanceID)
			if authToken != "" {
				req.Header.Set(workshop.CapabilityRuntimeAuthHeader, authToken)
			}
			return next.RoundTrip(req)
		})
	}
}

// RoundTrip implements [http.RoundTripper] by calling fn with req.
func (fn RoundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}
