package observationservice

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
)

const launchPolicyMaxVersion = "65535.65535.65535.65535"

var errLaunchPolicyRestoreFailed = errors.New("restore previous launch policy")

type launchPolicyBackend interface {
	ReadLocal(context.Context) ([]byte, error)
	ReadEffective(context.Context) ([]byte, error)
	WriteLocal(context.Context, []byte) error
	Refresh(context.Context) error
}

func applyLaunchPolicyGrants(
	ctx context.Context,
	backend launchPolicyBackend,
	previous []byte,
	registry *managedapps.Registry,
	baseline []string,
	grants map[string][]string,
) ([]byte, error) {
	candidate, err := managedapps.BuildGrantedLaunchPolicyXML(registry, baseline, grants)
	if err != nil {
		return nil, fmt.Errorf("build launch policy from grants: %w", err)
	}

	if err := installLaunchPolicy(ctx, backend, previous, candidate); err != nil {
		return nil, fmt.Errorf("apply launch policy grants: %w", err)
	}
	return candidate, nil
}

func installLaunchPolicy(
	ctx context.Context,
	backend launchPolicyBackend,
	previous, desired []byte,
) error {
	previousKey, err := launchPolicyKey(previous)
	if err != nil {
		return fmt.Errorf("read expected previous policy: %w", err)
	}
	desiredKey, err := launchPolicyKey(desired)
	if err != nil {
		return fmt.Errorf("read desired policy: %w", err)
	}

	local, err := backend.ReadLocal(ctx)
	if err != nil {
		return fmt.Errorf("read local policy: %w", err)
	}
	if err := checkLaunchPolicy(local, previousKey); err != nil {
		return fmt.Errorf("check local policy before import: %w", err)
	}
	if err := checkEffectiveLaunchPolicy(ctx, backend, previousKey); err != nil {
		return fmt.Errorf("check effective policy before import: %w", err)
	}

	if err := writeAndCheckLaunchPolicy(ctx, backend, desired, desiredKey); err != nil {
		restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()

		if restoreErr := writeAndCheckLaunchPolicy(restoreCtx, backend, local, previousKey); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("%w: %w", errLaunchPolicyRestoreFailed, restoreErr))
		}
		return err
	}
	return nil
}

func writeAndCheckLaunchPolicy(
	ctx context.Context,
	backend launchPolicyBackend,
	data []byte,
	wantKey string,
) error {
	if err := backend.WriteLocal(ctx, data); err != nil {
		return fmt.Errorf("write local launch policy: %w", err)
	}
	if err := backend.Refresh(ctx); err != nil {
		return fmt.Errorf("refresh launch policy: %w", err)
	}
	return checkEffectiveLaunchPolicy(ctx, backend, wantKey)
}

func checkEffectiveLaunchPolicy(
	ctx context.Context,
	backend launchPolicyBackend,
	wantKey string,
) error {
	data, err := backend.ReadEffective(ctx)
	if err != nil {
		return fmt.Errorf("read effective launch policy: %w", err)
	}
	if err := checkLaunchPolicy(data, wantKey); err != nil {
		return fmt.Errorf("verify effective launch policy: %w", err)
	}
	return nil
}

func checkLaunchPolicy(data []byte, wantKey string) error {
	key, err := launchPolicyKey(data)
	if err != nil {
		return err
	}
	if key != wantKey {
		return errors.New("launch policy differs from the expected policy")
	}
	return nil
}

type launchPolicyElement struct {
	XMLName    xml.Name
	Attributes []xml.Attr            `xml:",any,attr"`
	Children   []launchPolicyElement `xml:",any"`
	Text       string                `xml:",chardata"`
}

func launchPolicyKey(data []byte) (string, error) {
	var root launchPolicyElement
	if err := xml.Unmarshal(data, &root); err != nil {
		return "", fmt.Errorf("decode AppLocker XML: %w", err)
	}
	if root.XMLName != (xml.Name{Local: "AppLockerPolicy"}) {
		return "", errors.New("expected an AppLockerPolicy document")
	}
	return root.key(), nil
}

func (element launchPolicyElement) key() string {
	attributes := make([]string, 0, len(element.Attributes))
	for _, attr := range element.Attributes {
		value := attr.Value
		if element.XMLName.Local == "BinaryVersionRange" &&
			attr.Name.Local == "HighSection" && value == "*" {
			value = launchPolicyMaxVersion
		}
		if attr.Name.Local == "Id" || attr.Name.Local == "Path" {
			value = strings.ToLower(value)
		}
		attributes = append(attributes, fmt.Sprintf("%q=%q", attr.Name, value))
	}
	slices.Sort(attributes)

	children := make([]string, 0, len(element.Children))
	for _, child := range element.Children {
		if element.XMLName == (xml.Name{Local: "FilePathRule"}) &&
			child.XMLName == (xml.Name{Local: "Exceptions"}) &&
			len(child.Attributes) == 0 &&
			len(child.Children) == 0 &&
			strings.TrimSpace(child.Text) == "" {
			continue
		}
		children = append(children, child.key())
	}
	slices.Sort(children)

	return fmt.Sprintf("%q %q %q %q", element.XMLName, attributes, strings.TrimSpace(element.Text), children)
}
