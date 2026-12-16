package configs

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/mythologyli/zju-connect/internal/securefile"
	"go.yaml.in/yaml/v3"
)

type Diagnostics struct {
	Auth           bool `yaml:"auth" json:"auth"`
	Resource       bool `yaml:"resource" json:"resource"`
	ResourceValues bool `yaml:"resource_values" json:"resource_values"`
}

// Nil means inherit the profile, including when a flag defaults to false.
type RunOverrides struct {
	Resources      *string `json:"resources,omitempty"`
	Debug          *bool   `json:"debug,omitempty"`
	Auth           *bool   `json:"auth,omitempty"`
	Resource       *bool   `json:"resource,omitempty"`
	ResourceValues *bool   `json:"resource_values,omitempty"`
}

func (o *RunOverrides) Register(flags *flag.FlagSet) {
	flags.Func("resources", "full (default), summary or none", func(value string) error {
		o.Resources = &value
		return nil
	})
	register := func(name, usage string, target **bool) {
		flags.BoolFunc(name, usage, func(raw string) error {
			value, err := strconv.ParseBool(raw)
			if err == nil {
				*target = &value
			}
			return err
		})
	}
	register("debug", "verbose proxy and DNS logs", &o.Debug)
	register("auth-debug", "authentication diagnostics", &o.Auth)
	register("resource-debug", "resource field diagnostics", &o.Resource)
	register("resource-debug-values", "save sensitive raw resource data", &o.ResourceValues)
}

func ValidateResources(mode string) error {
	switch mode {
	case "full", "summary", "none":
		return nil
	}
	return errors.New("resources must be full, summary or none")
}

func (o RunOverrides) Validate() error {
	if o.Resources != nil {
		return ValidateResources(*o.Resources)
	}
	return nil
}

func (o RunOverrides) Apply(p *Profile) {
	if o.Resources != nil {
		p.Resources = *o.Resources
	}
	if o.Debug != nil {
		p.Debug = *o.Debug
	}
	if o.Auth != nil {
		p.Diagnostics.Auth = *o.Auth
	}
	if o.Resource != nil {
		p.Diagnostics.Resource = *o.Resource
	}
	if o.ResourceValues != nil {
		p.Diagnostics.ResourceValues = *o.ResourceValues
	}
}

func (p Profile) RunSettings() RunOverrides {
	mode, debug, d := p.Resources, p.Debug, p.Diagnostics
	return RunOverrides{&mode, &debug, &d.Auth, &d.Resource, &d.ResourceValues}
}

func ReadManagedSettings(path, id string) (Profile, string, error) {
	data, err := securefile.ReadLimited(path, MaxConfigBytes)
	if err != nil {
		return Profile{}, "", err
	}
	p, err := parseProfile(data, filepath.Dir(path), true)
	if err == nil && p.ID != id {
		err = errors.New("registered profile id changed")
	}
	return p, fmt.Sprintf("%x", sha256.Sum256(data)), err
}

// Edit only the requested keys in the original document. Never serialize a
// resolved Profile: it contains defaults, absolute paths and derived fields.
func SaveManagedSettings(path, id, revision string, changes RunOverrides) error {
	if err := changes.Validate(); err != nil {
		return err
	}
	data, err := securefile.ReadLimited(path, MaxConfigBytes)
	if err != nil {
		return err
	}
	if revision != fmt.Sprintf("%x", sha256.Sum256(data)) {
		return errors.New("配置文件已更改，请重新打开运行设置")
	}
	p, err := parseProfile(data, filepath.Dir(path), true)
	if err != nil {
		return err
	}
	if p.ID != id {
		return errors.New("registered profile id changed")
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	old := p
	changes.Apply(&p)
	if old.Resources == p.Resources && old.Debug == p.Debug && old.Diagnostics == p.Diagnostics {
		return nil
	}
	root := doc.Content[0]
	if old.Resources != p.Resources {
		settingNode(root, "resources").SetString(p.Resources)
	}
	if old.Debug != p.Debug {
		setBoolNode(root, "debug", p.Debug)
	}
	for _, item := range []struct {
		key       string
		old, next bool
	}{
		{"auth", old.Diagnostics.Auth, p.Diagnostics.Auth},
		{"resource", old.Diagnostics.Resource, p.Diagnostics.Resource},
		{"resource_values", old.Diagnostics.ResourceValues, p.Diagnostics.ResourceValues},
	} {
		if item.next != item.old {
			setBoolNode(settingNode(root, "diagnostics"), item.key, item.next)
		}
	}
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)
	if err := encoder.Encode(&doc); err != nil {
		return err
	}
	if err := encoder.Close(); err != nil {
		return err
	}
	if _, err := parseProfile(buf.Bytes(), filepath.Dir(path), true); err != nil {
		return err
	}
	current, err := securefile.ReadLimited(path, MaxConfigBytes)
	if err != nil || !bytes.Equal(current, data) {
		return errors.New("配置文件已更改，请重新打开运行设置")
	}
	return securefile.Write(path, buf.Bytes())
}

func settingNode(parent *yaml.Node, key string) *yaml.Node {
	for i := 0; i < len(parent.Content); i += 2 {
		if parent.Content[i].Value == key {
			return parent.Content[i+1]
		}
	}
	value := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	parent.Content = append(parent.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, value)
	return value
}

func setBoolNode(parent *yaml.Node, key string, value bool) {
	n := settingNode(parent, key)
	n.Kind, n.Tag, n.Value = yaml.ScalarNode, "!!bool", fmt.Sprint(value)
}
