package connection

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestUpdateConnectionFields(t *testing.T) {
	t.Parallel()

	providertest.CheckInPlaceFields(t, "scylladbcloud_cluster_connection", ResourceClusterConnection(), providertest.Fixture{
		Name: "tgw",
		State: func() *terraform.InstanceState {
			return &terraform.InstanceState{ID: "9", Attributes: map[string]string{
				"id":          "9",
				"name":        "conn",
				"cluster_id":  "3",
				"datacenter":  "AWS_US_EAST_1",
				"cidrlist.#":  "1",
				"cidrlist.0":  "10.0.0.0/16",
				"type":        "AWS_TGW_ATTACHMENT",
				"status":      "ACTIVE",
				"external_id": "tgw-attach-1",
				"data.%":      "1",
				"data.tgwid":  "tgw-1",
			}}
		},
		Config: map[string]cty.Value{
			"name":       cty.StringVal("conn"),
			"cluster_id": cty.NumberIntVal(3),
			"datacenter": cty.StringVal("AWS_US_EAST_1"),
			"cidrlist":   cty.ListVal([]cty.Value{cty.StringVal("10.0.0.0/16")}),
			"type":       cty.StringVal("AWS_TGW_ATTACHMENT"),
			"status":     cty.StringVal("ACTIVE"),
			"data":       cty.MapVal(map[string]cty.Value{"tgwid": cty.StringVal("tgw-1")}),
		},
		Serve: func(t testing.TB) (any, *scyllatest.Server) {
			var (
				mu      sync.Mutex
				status  = "ACTIVE"
				deleted bool
			)
			srv := scyllatest.New(t)
			srv.Handle(http.MethodPatch, connectionPath, func(_ *http.Request, body []byte) scyllatest.Response {
				var req model.ClusterConnectionUpdateRequest
				if err := json.Unmarshal(body, &req); err != nil {
					return scyllatest.Response{Status: http.StatusBadRequest, Error: "BAD_BODY"}
				}
				mu.Lock()
				defer mu.Unlock()
				status = req.Status
				return scyllatest.Response{}
			})
			srv.Handle(http.MethodGet, connectionPath, func(*http.Request, []byte) scyllatest.Response {
				mu.Lock()
				defer mu.Unlock()
				if deleted {
					return scyllatest.Response{Status: http.StatusNotFound, Error: "NOT_FOUND"}
				}
				return scyllatest.Response{Data: model.ClusterConnection{ID: 9, Status: status, ExternalID: "tgw-attach-1"}}
			})
			srv.Handle(http.MethodDelete, connectionPath, func(*http.Request, []byte) scyllatest.Response {
				mu.Lock()
				defer mu.Unlock()
				deleted = true
				return scyllatest.Response{}
			})
			// Connection 9 is not in the clusters of the new cluster_id values.
			for _, id := range []string{"8", "9"} {
				srv.Fail(http.MethodPatch, "/account/1/cluster/"+id+"/network/vpc/connection/9", http.StatusNotFound, "NOT_FOUND")
			}
			return srv.Client(t), srv
		},
		Values: map[string][2]cty.Value{
			"cluster_id": {cty.NumberIntVal(8), cty.NumberIntVal(9)},
			"status":     {cty.StringVal("INACTIVE"), cty.StringVal("ACTIVE")},
		},
	})
}
