package config

import (
	"bytes"
	"os"
	"path/filepath"

	"github.com/Obedience-Corp/fest/internal/errors"
	"github.com/Obedience-Corp/fest/internal/yamlutil"
	"gopkg.in/yaml.v3"
)

const approvalJudgeHookName = "approval_judge"

// SetApprovalJudge declares the approval judge in .festival/config.yaml and
// returns the file's path. The rest of the file, comments included, is kept.
// An approval judge that is already declared is never replaced.
func SetApprovalJudge(festivalsRoot, command string) (string, error) {
	path := filepath.Join(festivalsRoot, DotFestivalDir, WorkspaceConfigFileName)
	if _, err := EnsureWorkspaceConfig(festivalsRoot); err != nil {
		return path, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return path, errors.IO("reading workspace config", err).WithField("path", path)
	}
	updated, err := withApprovalJudge(data, command)
	if err != nil {
		return path, errors.Wrap(err, "adding the approval judge").WithField("path", path)
	}
	if err := os.WriteFile(path, updated, filePermissions); err != nil {
		return path, errors.IO("writing workspace config", err).WithField("path", path)
	}
	return path, nil
}

func withApprovalJudge(data []byte, command string) ([]byte, error) {
	var before WorkspaceConfig
	var keys map[string]yaml.Node
	if err := yaml.Unmarshal(data, &keys); err != nil {
		return nil, errors.Parse("parsing workspace config", err)
	}
	if err := yaml.Unmarshal(data, &before); err != nil {
		return nil, errors.Parse("parsing workspace config", err)
	}
	if def, ok := before.Hooks.Definitions[approvalJudgeHookName]; ok {
		return nil, errors.Validation("an approval judge is already declared").
			WithField("command", def.Command).
			WithHint("edit hooks.definitions.approval_judge in the config file to change it")
	}

	block, err := yamlutil.Marshal(map[string]any{"hooks": HooksConfig{
		Definitions: map[string]HookDefinition{approvalJudgeHookName: {Command: command}},
	}})
	if err != nil {
		return nil, errors.Wrap(err, "rendering the approval judge")
	}

	var updated []byte
	_, declared := keys["hooks"]
	switch {
	case declared:
		updated, err = insertApprovalJudge(data, command)
	case bytes.Contains(data, commentedHooksPlaceholder()):
		live := append([]byte("\n# Approval judge: checks finished work, so fewer checkpoints wait for you.\n"), block...)
		updated = bytes.Replace(data, commentedHooksPlaceholder(), live, 1)
	default:
		updated = append(append(bytes.TrimRight(data, "\n"), "\n\n"...), block...)
	}
	if err != nil {
		return nil, err
	}

	var after WorkspaceConfig
	if err := yaml.Unmarshal(updated, &after); err != nil {
		return nil, errors.Parse("checking the updated workspace config", err)
	}
	if after.Hooks.Definitions[approvalJudgeHookName].Command != command {
		return nil, errors.Validation("the approval judge could not be added to this config file").
			WithHint("add hooks.definitions.approval_judge by hand")
	}
	return updated, nil
}

func insertApprovalJudge(data []byte, command string) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, errors.Parse("parsing workspace config", err)
	}
	if len(doc.Content) == 0 {
		return nil, errors.Validation("workspace config is empty")
	}
	judge := childMapping(childMapping(childMapping(doc.Content[0], "hooks"), "definitions"), approvalJudgeHookName)
	judge.Content = []*yaml.Node{
		{Kind: yaml.ScalarNode, Value: "command"},
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: command},
	}
	return yamlutil.Marshal(&doc)
}

// childMapping returns the mapping under key, adding or emptying it as needed.
func childMapping(parent *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(parent.Content); i += 2 {
		if parent.Content[i].Value != key {
			continue
		}
		child := parent.Content[i+1]
		if child.Kind != yaml.MappingNode {
			child.Kind, child.Tag, child.Value = yaml.MappingNode, "!!map", ""
		}
		child.Style = 0
		return child
	}
	child := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	parent.Content = append(parent.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, child)
	return child
}
