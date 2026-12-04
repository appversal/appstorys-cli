package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Path returns the repo config path for root, or explicit when set.
func Path(root, explicit string) string {
	if explicit != "" {
		return explicit
	}
	return filepath.Join(root, repoConfigFileName)
}

// WriteLink sets the `link:` section of the config file at path, creating
// the file if needed. Every other key and comment is left as it was.
func WriteLink(path string, link LinkConfig) error {
	var doc yaml.Node
	data, err := os.ReadFile(path)
	switch {
	case err == nil && len(bytes.TrimSpace(data)) > 0:
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return &ConfigError{Path: path, Err: err}
		}
	case err == nil || os.IsNotExist(err):
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	default:
		return &ConfigError{Path: path, Err: err}
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return &ConfigError{Path: path, Err: fmt.Errorf("top level is not a mapping")}
	}
	root := doc.Content[0]

	var value yaml.Node
	if err := value.Encode(link); err != nil {
		return err
	}
	value.HeadComment = ""
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "link" {
			root.Content[i+1] = &value
			return encodeTo(path, &doc)
		}
	}
	key := &yaml.Node{Kind: yaml.ScalarNode, Value: "link",
		HeadComment: "Written by `appstorys-cli link`. Commit it: path_key makes everyone's hashed paths agree, and is never sent."}
	root.Content = append(root.Content, key, &value)
	return encodeTo(path, &doc)
}

func encodeTo(path string, doc *yaml.Node) error {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}
