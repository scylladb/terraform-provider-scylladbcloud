package provider

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/xfail"
)

// inPlaceFields lists, for each resource, the fields that the user can set
// and that are not ForceNew. A field in a block has its full path. The value
// is the unit test, as "package.TestName", that shows that a change to the
// field reaches the API or replaces the resource.
var inPlaceFields = map[string]map[string]string{
	"scylladbcloud_cluster": {
		"min_nodes":                                 "cluster.TestUpdateMinNodes",
		"scaling.instance_families":                 "cluster.TestUpdateScaling",
		"scaling.instance_types":                    "cluster.TestUpdateScaling",
		"scaling.storage_policy.min_gb":             "cluster.TestUpdateScaling",
		"scaling.storage_policy.target_utilization": "cluster.TestUpdateScaling",
		"scaling.vcpu_policy.min":                   "cluster.TestUpdateScaling",
		"backup_retention_days":                     "cluster.TestUpdateBackupRetentionDays",
		// CustomizeDiff replaces the cluster.
		"replication_factor": "cluster.TestReplicationFactorPlan",
	},
	"scylladbcloud_cluster_connection": {
		"name":     "connection.TestUpdateConnection",
		"cidrlist": "connection.TestUpdateConnection",
		"status":   "connection.TestUpdateConnection",
	},
	"scylladbcloud_stack": {
		"attributes": "stack.TestUpdateStack",
	},
}

// brokenFields are the fields whose change plans an Update that cannot work.
// When a fix makes a field ForceNew, its xfail passes and fails the test. A
// fix that sends the field in Update moves it to inPlaceFields.
var brokenFields = map[string][]string{
	"scylladbcloud_allowlist_rule":     {"cluster_id"},
	"scylladbcloud_vpc_peering":        {"allow_cql", "cluster_id"},
	"scylladbcloud_cluster_connection": {"cluster_id", "data"},
	"scylladbcloud_serverless_cluster": {"cluster_id", "enable_dns"},
}

const brokenFieldsTicket = "CLOUD-5782"

// TestFieldsReplaceOrUpdate checks review rule 3 of CONTRIBUTING.md: a change
// to a field that the user can set replaces the resource or reaches the API.
func TestFieldsReplaceOrUpdate(t *testing.T) {
	t.Parallel()

	resources := New(context.Background()).ResourcesMap
	for list, names := range map[string][]string{
		"inPlaceFields": slices.Sorted(maps.Keys(inPlaceFields)),
		"brokenFields":  slices.Sorted(maps.Keys(brokenFields)),
	} {
		for _, name := range names {
			if resources[name] == nil {
				t.Errorf("%s is not a resource. Remove it from %s", name, list)
			}
		}
	}

	for _, name := range slices.Sorted(maps.Keys(resources)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			updatable := updatableFields(resources[name].Schema, "")
			var unlisted []string
			for _, field := range updatable {
				if _, ok := inPlaceFields[name][field]; !ok && !slices.Contains(brokenFields[name], field) {
					unlisted = append(unlisted, field)
				}
			}
			if len(unlisted) > 0 {
				t.Errorf("the fields %v are not ForceNew and not in inPlaceFields. "+
					"Make each one ForceNew, or send it to the API in Update and add a unit test for it", unlisted)
			}

			for _, field := range slices.Sorted(maps.Keys(inPlaceFields[name])) {
				if !slices.Contains(updatable, field) {
					t.Errorf("inPlaceFields has %q, which is not a field without ForceNew. Remove it", field)
				}
				if slices.Contains(brokenFields[name], field) {
					t.Errorf("%q is in inPlaceFields and in brokenFields. Remove it from brokenFields", field)
				}
				if test := inPlaceFields[name][field]; !testExists(t, test) {
					t.Errorf("the test %s of the field %q does not exist", test, field)
				}
			}
		})
	}

	for _, name := range slices.Sorted(maps.Keys(brokenFields)) {
		r := resources[name]
		if r == nil {
			continue
		}
		for _, field := range brokenFields[name] {
			t.Run(name+"/"+field, func(t *testing.T) {
				t.Parallel()
				xfail.Run(t, brokenFieldsTicket, func(t *xfail.T) {
					if slices.Contains(updatableFields(r.Schema, ""), field) {
						t.Errorf("a change to %q plans an Update that cannot work", field)
					}
				})
			})
		}
	}
}

// updatableFields returns the paths of the fields that the user can set and
// that a change does not replace. For a block, it returns the fields in the
// block, or the block itself if it has none. ForceNew on a block applies to
// all its fields.
func updatableFields(fields map[string]*schema.Schema, prefix string) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		s := fields[name]
		settable := s.Optional || s.Required
		switch r, isBlock := s.Elem.(*schema.Resource); {
		case s.ForceNew:
		case isBlock:
			inner := updatableFields(r.Schema, prefix+name+".")
			if len(inner) == 0 && settable {
				inner = []string{prefix + name}
			}
			out = append(out, inner...)
		case settable:
			out = append(out, prefix+name)
		}
	}
	return out
}

// testExists reports whether the test "package.TestName" is in the test files
// of internal/provider/package that build without tags.
func testExists(t *testing.T, test string) bool {
	t.Helper()
	pkg, fn, ok := strings.Cut(test, ".")
	if !ok || !strings.HasPrefix(fn, "Test") {
		return false
	}
	files, err := filepath.Glob(filepath.Join(pkg, "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		if hasBuildTag(f) {
			continue
		}
		for _, d := range f.Decls {
			if d, ok := d.(*ast.FuncDecl); ok && d.Recv == nil && d.Name.Name == fn {
				return true
			}
		}
	}
	return false
}

func hasBuildTag(f *ast.File) bool {
	for _, g := range f.Comments {
		if g.Pos() >= f.Package {
			break
		}
		for _, c := range g.List {
			if strings.HasPrefix(c.Text, "//go:build") {
				return true
			}
		}
	}
	return false
}
