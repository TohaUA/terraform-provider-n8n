package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
	"github.com/tohaua/terraform-provider-n8n/internal/jsonsubset"
)

// optionalSections are left out of a definition when empty, because n8n
// returns them empty even if nobody ever set them.
var optionalSections = []string{"nodeGroups", "pinData"}

// normalizeDefinition keeps the parts of a workflow document that Terraform
// manages. A file exported from the n8n UI also carries IDs, tags and metadata,
// which n8n refuses to accept back.
func normalizeDefinition(s string) (map[string]any, error) {
	v, err := jsonsubset.Decode(s)
	if err != nil {
		return nil, fmt.Errorf("not valid JSON: %w", err)
	}
	doc, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("the definition must be a JSON object")
	}
	nodes, ok := doc["nodes"].([]any)
	if !ok {
		return nil, errors.New(`"nodes" is required and must be an array`)
	}
	for i, n := range nodes {
		if _, ok := n.(map[string]any); !ok {
			return nil, fmt.Errorf(`"nodes" must contain objects, but element %d is not one`, i)
		}
	}
	connections, ok := doc["connections"].(map[string]any)
	if !ok {
		return nil, errors.New(`"connections" is required and must be an object`)
	}
	settings := map[string]any{}
	if raw := doc["settings"]; raw != nil {
		if settings, ok = raw.(map[string]any); !ok {
			return nil, errors.New(`"settings" must be an object`)
		}
	}
	out := map[string]any{"nodes": nodes, "connections": connections, "settings": settings}
	for _, k := range optionalSections {
		if !isEmptyJSON(doc[k]) {
			out[k] = doc[k]
		}
	}
	return out, nil
}

func isEmptyJSON(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

func remoteDefinition(w *client.Workflow) map[string]any {
	out := map[string]any{"nodes": w.Nodes, "connections": w.Connections, "settings": w.Settings}
	if w.Nodes == nil {
		out["nodes"] = []any{}
	}
	if w.Connections == nil {
		out["connections"] = map[string]any{}
	}
	if w.Settings == nil {
		out["settings"] = map[string]any{}
	}
	if len(w.NodeGroups) > 0 {
		out["nodeGroups"] = w.NodeGroups
	}
	if len(w.PinData) > 0 {
		out["pinData"] = w.PinData
	}
	return out
}

func sameDefinition(a, b string) bool {
	x, errX := normalizeDefinition(a)
	y, errY := normalizeDefinition(b)
	return errX == nil && errY == nil && jsonsubset.Contains(x, y) && jsonsubset.Contains(y, x)
}

// reconcileDefinition returns prior unchanged while the remote workflow still
// matches it, so that fields n8n adds do not show up as drift. It leaves out
// optional sections that prior does not have: once in the state, they would
// look like something the user removed, and the next apply would delete them.
func reconcileDefinition(prior string, remote map[string]any) (string, error) {
	var configured map[string]any
	if prior != "" {
		var err error
		if configured, err = normalizeDefinition(prior); err != nil {
			return "", err
		}
		// n8n drops settings that equal the instance default, so a missing
		// one does not mean that somebody changed it.
		settings := maps.Clone(configured["settings"].(map[string]any))
		remoteSettings, _ := remote["settings"].(map[string]any)
		maps.DeleteFunc(settings, func(k string, _ any) bool {
			_, ok := remoteSettings[k]
			return !ok
		})
		configured["settings"] = settings
		if jsonsubset.ContainsRounded(remote, configured) && !editedByAdding(remote, configured) {
			return prior, nil
		}
	}
	managed := maps.Clone(remote)
	for _, k := range optionalSections {
		if _, ok := configured[k]; !ok {
			delete(managed, k)
		}
	}
	b, err := json.Marshal(managed)
	return string(b), err
}

// editedByAdding finds the additions that people make and n8n does not: new
// connections and disabled nodes. It expects a remote that contains configured.
func editedByAdding(remote, configured map[string]any) bool {
	if !jsonsubset.ContainsRounded(configured["connections"], remote["connections"]) {
		return true
	}
	nodes, _ := remote["nodes"].([]any)
	mine, _ := configured["nodes"].([]any)
	for i := range min(len(nodes), len(mine)) {
		theirs, _ := nodes[i].(map[string]any)
		own, _ := mine[i].(map[string]any)
		if _, set := own["disabled"]; !set && theirs["disabled"] == true {
			return true
		}
	}
	return false
}

// carryNodeIDs fills in the IDs that n8n generated for nodes configured
// without one. Without them every update would give those nodes new IDs, and
// webhooks a new address. Names that are not unique cannot be matched.
func carryNodeIDs(configured, remote []any) []any {
	byName := uniqueByName(remote)
	mine := uniqueByName(configured)
	out := make([]any, len(configured))
	for i, n := range configured {
		out[i] = n
		node, _ := n.(map[string]any)
		name, _ := node["name"].(string)
		old, known := byName[name]
		if _, unique := mine[name]; !known || !unique {
			continue
		}
		node = maps.Clone(node)
		for _, k := range []string{"id", "webhookId"} {
			if _, set := node[k]; !set && old[k] != nil {
				node[k] = old[k]
			}
		}
		out[i] = node
	}
	return out
}

func uniqueByName(nodes []any) map[string]map[string]any {
	out := map[string]map[string]any{}
	seen := map[string]bool{}
	for _, n := range nodes {
		node, _ := n.(map[string]any)
		name, _ := node["name"].(string)
		if name == "" {
			continue
		}
		if seen[name] {
			delete(out, name)
			continue
		}
		seen[name] = true
		out[name] = node
	}
	return out
}

// renamedNodes names the nodes that carryNodeIDs loses track of: gone from the
// definition while a new one without an ID appears. The old one may have an ID
// that n8n generated, which the state holds after an import or an edit in n8n.
func renamedNodes(old, updated []any) []string {
	before, after := nodeNames(old), nodeNames(updated)
	added := slices.ContainsFunc(updated, func(n any) bool {
		name, hasID := nodeIdentity(n)
		return name != "" && !hasID && !before[name]
	})
	if !added {
		return nil
	}
	kept := map[any]bool{}
	for _, n := range updated {
		if node, _ := n.(map[string]any); node["id"] != nil {
			kept[node["id"]] = true
		}
	}
	var out []string
	for _, n := range old {
		name, _ := nodeIdentity(n)
		node, _ := n.(map[string]any)
		if name != "" && !kept[node["id"]] && !after[name] && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func nodeNames(nodes []any) map[string]bool {
	out := map[string]bool{}
	for _, n := range nodes {
		name, _ := nodeIdentity(n)
		out[name] = true
	}
	return out
}

func nodeIdentity(n any) (name string, hasID bool) {
	node, _ := n.(map[string]any)
	name, _ = node["name"].(string)
	_, hasID = node["id"]
	return name, hasID
}

func removedSettings(old, updated map[string]any) []string {
	var out []string
	for k := range old {
		if _, ok := updated[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// publishedState decides what "published" reads as. A live workflow with an
// unpublished draft must differ from the configuration either way: from true,
// so that the draft gets replaced, and from false, so that it is taken down.
func publishedState(prior types.Bool, w *client.Workflow) bool {
	return publishedVersion(prior, w.VersionID, w.ActiveVersionID)
}

func publishedVersion(prior types.Bool, current, active string) bool {
	return active != "" && (!prior.ValueBool() || active == current)
}

type definitionValidator struct{}

func (definitionValidator) Description(context.Context) string {
	return "must be a workflow document with nodes and connections"
}

func (v definitionValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (definitionValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := normalizeDefinition(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid workflow definition", err.Error())
	}
}

// ignoreFormatting plans no change when only the layout of the JSON, or a key
// that is not managed, differs from the state.
type ignoreFormatting struct {
	same func(a, b string) bool
}

func (ignoreFormatting) Description(context.Context) string {
	return "Ignores formatting and unmanaged keys."
}

func (m ignoreFormatting) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func (m ignoreFormatting) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || req.PlanValue.IsNull() || req.PlanValue.IsUnknown() {
		return
	}
	if m.same(req.StateValue.ValueString(), req.PlanValue.ValueString()) {
		resp.PlanValue = req.StateValue
	}
}
