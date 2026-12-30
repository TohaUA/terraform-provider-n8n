package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const fakeProject = "PROJECT1"

type fakeFolder struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Parent    *string `json:"parentFolderId"`
	Workflows int     `json:"totalWorkflows"`
}

// fakeFolders imitates n8n 3.7.6's folder API as measured on a registered
// instance. The throwaway n8n is unregistered and refuses every folder call.
type fakeFolders struct {
	mu      sync.Mutex
	folders map[string]*fakeFolder
	deletes int
	next    int
}

func newFakeFolders(t *testing.T) (*fakeFolders, string) {
	t.Helper()
	f := &fakeFolders{folders: map[string]*fakeFolder{}}
	mux := http.NewServeMux()
	const base = "/api/v1/projects/{project}/folders"
	mux.HandleFunc("POST "+base, f.create)
	mux.HandleFunc("GET "+base, f.list)
	mux.HandleFunc("GET "+base+"/{id}", f.get)
	mux.HandleFunc("PATCH "+base+"/{id}", f.update)
	mux.HandleFunc("DELETE "+base+"/{id}", f.remove)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return f, fmt.Sprintf("provider \"n8n\" {\n  base_url = %q\n  api_key  = \"fake\"\n}\n", srv.URL)
}

func answer(w http.ResponseWriter, status int, v any) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeFolders) create(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name   string  `json:"name"`
		Parent *string `json:"parentFolderId"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	f.next++
	n := &fakeFolder{ID: fmt.Sprintf("F%d", f.next), Name: in.Name, Parent: in.Parent}
	f.folders[n.ID] = n
	answer(w, http.StatusCreated, n)
}

func (f *fakeFolders) list(w http.ResponseWriter, r *http.Request) {
	var filter struct{ Name string }
	_ = json.Unmarshal([]byte(r.URL.Query().Get("filter")), &filter)
	data := []any{}
	for _, n := range f.folders {
		if strings.Contains(n.Name, filter.Name) {
			data = append(data, map[string]any{"id": n.ID, "name": n.Name, "homeProject": map[string]any{"id": fakeProject}})
		}
	}
	answer(w, http.StatusOK, map[string]any{"count": len(data), "data": data})
}

func (f *fakeFolders) find(w http.ResponseWriter, r *http.Request) *fakeFolder {
	n := f.folders[r.PathValue("id")]
	if n == nil {
		answer(w, http.StatusNotFound, map[string]string{"message": "Could not find the folder: " + r.PathValue("id")})
	}
	return n
}

func (f *fakeFolders) get(w http.ResponseWriter, r *http.Request) {
	n := f.find(w, r)
	if n == nil {
		return
	}
	subs := 0
	for _, o := range f.folders {
		if o.Parent != nil && *o.Parent == n.ID {
			subs++
		}
	}
	answer(w, http.StatusOK, map[string]any{"id": n.ID, "name": n.Name, "parentFolderId": n.Parent, "totalWorkflows": n.Workflows, "totalSubFolders": subs})
}

func (f *fakeFolders) update(w http.ResponseWriter, r *http.Request) {
	n := f.find(w, r)
	if n == nil {
		return
	}
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	if name, ok := in["name"].(string); ok {
		n.Name = name
	}
	if raw, sent := in["parentFolderId"]; sent {
		parent, ok := raw.(string)
		if !ok {
			answer(w, http.StatusBadRequest, map[string]string{"message": "request/body/parentFolderId Invalid input: expected string, received null"})
			return
		}
		switch parent {
		case "":
		case "0":
			n.Parent = nil
		default:
			n.Parent = &parent
		}
	}
	answer(w, http.StatusOK, n)
}

func (f *fakeFolders) remove(w http.ResponseWriter, r *http.Request) {
	if n := f.find(w, r); n != nil {
		f.deletes++
		delete(f.folders, n.ID)
		w.WriteHeader(http.StatusNoContent)
	}
}

func folderTest(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	resource.ParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: testAccFactories, Steps: steps})
}

func TestAccFolder_basic(t *testing.T) {
	_, provider := newFakeFolders(t)
	cfg := func(name, parent string) string {
		return provider + fmt.Sprintf(`
resource "n8n_folder" "a" { name = "a" }
resource "n8n_folder" "b" {
  name = %q
  %s
}
`, name, parent)
	}
	inA := "parent_folder_id = n8n_folder.a.id"
	folderTest(t,
		resource.TestStep{
			Config: cfg("b", inA),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("n8n_folder.b", tfjsonpath.New("project_id"), knownvalue.StringExact(fakeProject)),
				statecheck.ExpectKnownValue("n8n_folder.b", tfjsonpath.New("parent_folder_id"), knownvalue.StringRegexp(regexp.MustCompile(`^F\d$`))),
			},
		},
		resource.TestStep{Config: cfg("b", inA), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{Config: cfg("b2", inA)},
		resource.TestStep{
			ResourceName: "n8n_folder.b", ImportState: true, ImportStateVerify: true,
			ImportStateIdFunc: func(s *terraform.State) (string, error) {
				id, err := resourceID(s, "n8n_folder.b")
				return fakeProject + "/" + id, err
			},
		},
		resource.TestStep{
			ResourceName: "n8n_folder.b", ImportState: true, ImportStateVerify: true,
			ImportStateIdFunc: func(s *terraform.State) (string, error) {
				id, err := resourceID(s, "n8n_folder.b")
				return "personal/" + id, err
			},
		},
		resource.TestStep{Config: cfg("b2", "")},
		resource.TestStep{Config: cfg("b2", ""), ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccFolder_badImportID(t *testing.T) {
	_, provider := newFakeFolders(t)
	cfg := provider + `resource "n8n_folder" "a" { name = "a" }`
	folderTest(t,
		resource.TestStep{Config: cfg},
		resource.TestStep{Config: cfg, ResourceName: "n8n_folder.a", ImportState: true, ImportStateId: "F1", ExpectError: regexp.MustCompile(`project_id/folder_id`)},
	)
}

func TestAccFolder_refusesToDeleteNonEmpty(t *testing.T) {
	fake, provider := newFakeFolders(t)
	cfg := provider + `resource "n8n_folder" "a" { name = "a" }`
	setWorkflows := func(n int) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		for _, f := range fake.folders {
			f.Workflows = n
		}
	}
	folderTest(t,
		resource.TestStep{Config: cfg},
		resource.TestStep{
			PreConfig:   func() { setWorkflows(2) },
			Config:      provider,
			ExpectError: regexp.MustCompile(`2\s+workflow`),
		},
		resource.TestStep{
			PreConfig: func() {
				fake.mu.Lock()
				sent := fake.deletes
				fake.mu.Unlock()
				if sent != 0 {
					t.Error("DELETE was sent for a folder that holds workflows")
				}
				setWorkflows(0)
			},
			Config: provider,
		},
	)
}

func TestAccFolder_projectChangeIsAnError(t *testing.T) {
	_, provider := newFakeFolders(t)
	folderTest(t,
		resource.TestStep{Config: provider + `resource "n8n_folder" "a" { name = "a" }`},
		resource.TestStep{
			Config:      provider + "resource \"n8n_folder\" \"a\" {\n name = \"a\"\n project_id = \"OTHER\"\n}",
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`cannot\s+move`),
		},
	)
}

func TestAccFolder_disappears(t *testing.T) {
	fake, provider := newFakeFolders(t)
	cfg := provider + `resource "n8n_folder" "a" { name = "a" }`
	folderTest(t,
		resource.TestStep{
			Config: cfg,
			Check: func(*terraform.State) error {
				fake.mu.Lock()
				defer fake.mu.Unlock()
				clear(fake.folders)
				return nil
			},
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{Config: cfg},
	)
}

func TestAccFolder_unregistered(t *testing.T) {
	if os.Getenv("N8N_FOLDERS_LICENSED") != "" {
		t.Skip("this instance is registered")
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		Steps: []resource.TestStep{{
			Config:      `resource "n8n_folder" "a" { name = "tfacc-unregistered" }`,
			ExpectError: regexp.MustCompile(`registered\s+for\s+the\s+Community\s+edition`),
		}},
	})
}
