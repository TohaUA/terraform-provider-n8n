package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
	"github.com/tohaua/terraform-provider-n8n/internal/jsonsubset"
)

// personalisation is generated at random when it is not configured. n8n has no
// way to remove it, so it is managed only while the configuration has it.
const personalisation = "personalisation"

func decodeConfig(s string) (map[string]any, error) {
	doc, err := decodeObject(s)
	if err != nil {
		return nil, err
	}
	name, _ := doc["name"].(string)
	if n := textLength(name); n < 1 || n > 128 {
		return nil, errors.New(`"name" is required and must be a text of 1 to 128 characters`)
	}
	if _, ok := doc["model"].(string); !ok {
		return nil, errors.New(`"model" is required and must be a text; leave it empty for an agent without a model`)
	}
	if _, ok := doc["instructions"].(string); !ok {
		return nil, errors.New(`"instructions" is required and must be a text`)
	}
	return doc, nil
}

// decodeTools checks the shape strictly, because tools cannot be corrected
// once the agent exists.
func decodeTools(s string) (map[string]any, error) {
	doc, err := decodeObject(s)
	if err != nil {
		return nil, err
	}
	for id, v := range doc {
		tool, _ := v.(map[string]any)
		if _, ok := tool["code"].(string); !ok {
			return nil, fmt.Errorf(`tool %q must be an object with its source text in "code"`, id)
		}
		descriptor, _ := tool["descriptor"].(map[string]any)
		if name, _ := descriptor["name"].(string); name == "" {
			return nil, fmt.Errorf(`tool %q must have a "descriptor" object with a "name"`, id)
		}
		for k := range tool {
			if k != "code" && k != "descriptor" {
				return nil, fmt.Errorf(`tool %q has the unknown key %q; only "code" and "descriptor" are allowed`, id, k)
			}
		}
	}
	return doc, nil
}

// customToolIDs returns the custom tools that a configuration refers to.
func customToolIDs(config map[string]any) []string {
	var out []string
	tools, _ := config["tools"].([]any)
	for _, t := range tools {
		tool, _ := t.(map[string]any)
		if id, ok := tool["id"].(string); ok && tool["type"] == "custom" {
			out = append(out, id)
		}
	}
	return out
}

// unattachedTools names custom tools in n8n that no configuration refers to and
// that the plan did not show.
func unattachedTools(current *client.Agent, stateTools, planTools types.String) []string {
	used := customToolIDs(current.Config)
	shown := map[string]any{}
	if !planTools.IsNull() {
		if v, err := decodeObject(stateTools.ValueString()); err == nil {
			shown = v
		}
	}
	var out []string
	for _, id := range slices.Sorted(maps.Keys(current.Tools)) {
		if _, ok := shown[id]; !ok && !slices.Contains(used, id) {
			out = append(out, id)
		}
	}
	return out
}

func pinnedSkillIDs(config map[string]any) []string {
	var out []string
	skills, _ := config["skills"].([]any)
	for _, s := range skills {
		skill, _ := s.(map[string]any)
		id, _ := skill["id"].(string)
		if version, _ := skill["versionId"].(string); version != "" {
			out = append(out, id)
		}
	}
	return out
}

func sameSection(a, b any) bool {
	return isBlankJSON(a) && isBlankJSON(b) || sameRemote(a, b)
}

func isBlankJSON(v any) bool {
	s, ok := v.(string)
	return isEmptyJSON(v) || ok && strings.TrimSpace(s) == ""
}

// essentials leaves out empty sections, which mean the same as missing ones.
func essentials(config map[string]any, keepPersonalisation bool) map[string]any {
	out := maps.Clone(config)
	maps.DeleteFunc(out, func(k string, v any) bool {
		return isBlankJSON(v) || k == personalisation && !keepPersonalisation
	})
	return out
}

func sameJSON(a, b string) bool {
	x, errX := jsonsubset.Decode(a)
	y, errY := jsonsubset.Decode(b)
	return errX == nil && errY == nil && jsonsubset.Contains(x, y) && jsonsubset.Contains(y, x)
}

func sameConfig(a, b string) bool {
	x, errX := decodeObject(a)
	y, errY := decodeObject(b)
	if errX != nil || errY != nil {
		return false
	}
	x, y = essentials(x, true), essentials(y, true)
	return jsonsubset.Contains(x, y) && jsonsubset.Contains(y, x)
}

func sameRemote(a, b any) bool {
	return jsonsubset.ContainsRounded(a, b) && jsonsubset.ContainsRounded(b, a)
}

// reconcileConfig returns prior unchanged while remote is still what n8n made of
// it. Saved is that copy: n8n trims texts, adds defaults and drops unknown keys,
// and only its own copy tells those from a change that somebody made.
func reconcileConfig(prior string, saved, remote map[string]any) (string, error) {
	var configured map[string]any
	if prior != "" {
		var err error
		if configured, err = decodeObject(prior); err != nil {
			return "", err
		}
		reference := saved
		if reference == nil {
			reference = configured
		}
		_, managed := configured[personalisation]
		if sameRemote(essentials(remote, managed), essentials(reference, managed)) {
			return prior, nil
		}
	}
	out := maps.Clone(remote)
	maps.DeleteFunc(out, func(k string, v any) bool {
		if _, ok := configured[k]; ok {
			return false
		}
		if k == personalisation {
			return true
		}
		derived, known := saved[k]
		return prior != "" && (isBlankJSON(v) || known && sameRemote(derived, v))
	})
	if out == nil {
		out = map[string]any{}
	}
	b, err := json.Marshal(out)
	return string(b), err
}

// updateConfig returns the body of an update. n8n keeps a section that is left
// out, so one that the configuration does not have is emptied explicitly.
func updateConfig(configured, remote map[string]any) map[string]any {
	out := maps.Clone(configured)
	for k, v := range remote {
		if _, ok := configured[k]; ok || k == personalisation || isBlankJSON(v) {
			continue
		}
		switch v.(type) {
		case []any:
			out[k] = []any{}
		case map[string]any:
			out[k] = map[string]any{}
		case string:
			out[k] = ""
		}
		// n8n refuses an empty object here.
		if k == "memory" {
			out[k] = map[string]any{"enabled": false, "storage": "n8n"}
		}
	}
	return out
}

// droppedKeys names configured keys that remote does not have.
func droppedKeys(configured, remote map[string]any) []string {
	dropped, _ := notKept(configured, remote, "")
	return dropped
}

// lostReferences names configured values that n8n emptied. It does that to
// references to credentials, skills, tools and agents that it cannot find.
func lostReferences(configured, remote map[string]any) []string {
	_, lost := notKept(configured, remote, "")
	return lost
}

func notKept(configured, remote any, at string) (dropped, lost []string) {
	add := func(v, r any, at string) {
		d, l := notKept(v, r, at)
		dropped, lost = append(dropped, d...), append(lost, l...)
	}
	switch c := configured.(type) {
	case map[string]any:
		r, _ := remote.(map[string]any)
		for _, k := range slices.Sorted(maps.Keys(c)) {
			key := strings.TrimPrefix(at+"."+k, ".")
			if got, ok := r[k]; ok {
				add(c[k], got, key)
			} else if !isBlankJSON(c[k]) {
				dropped = append(dropped, key)
			}
		}
	case []any:
		r, _ := remote.([]any)
		if len(r) != len(c) {
			return nil, []string{at}
		}
		for i := range c {
			add(c[i], r[i], fmt.Sprintf("%s[%d]", at, i))
		}
	case string:
		if remote == "" && !isBlankJSON(c) {
			return nil, []string{at}
		}
	}
	return dropped, lost
}

// requiredKeys stands for a configuration that is not known yet.
var requiredKeys = map[string]any{"name": nil, "model": nil, "instructions": nil}

// unlistedKeys names the sections of config that updated lacks and an update
// therefore empties.
func unlistedKeys(config, updated map[string]any) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(config)) {
		// n8n adds these itself for the web search of some models.
		if k == "providerTools" && hasWebSearch(updated) {
			continue
		}
		if _, ok := updated[k]; !ok && k != personalisation && !isBlankJSON(config[k]) {
			out = append(out, k)
		}
	}
	return out
}

func hasWebSearch(config map[string]any) bool {
	section, _ := config["config"].(map[string]any)
	return !isBlankJSON(section["webSearch"])
}

// changedTools names tools that n8n would have to add or change. Removing one is
// possible: n8n deletes a tool that the configuration no longer refers to.
func changedTools(old, updated string) ([]string, error) {
	before, err := decodeObject(old)
	if err != nil {
		return nil, err
	}
	after, err := decodeObject(updated)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, id := range slices.Sorted(maps.Keys(after)) {
		if !sameRemote(before[id], after[id]) {
			out = append(out, id)
		}
	}
	return out, nil
}

// jsonValidator rejects what decode rejects.
type jsonValidator struct {
	what   string
	decode func(string) (map[string]any, error)
}

func (v jsonValidator) Description(context.Context) string { return "must be a valid " + v.what }

func (v jsonValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v jsonValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := v.decode(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid "+v.what, err.Error())
	}
}
