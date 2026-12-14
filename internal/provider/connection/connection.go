package connection

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/customdiff"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/retry"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

const (
	clusterConnectionRetryTimeout  = 40 * time.Minute
	clusterConnectionDeleteTimeout = 90 * time.Minute
)

// clusterConnectionRetryDelay is the wait before the first status check. It
// is a variable so that unit tests can set it to 0.
var clusterConnectionRetryDelay = 5 * time.Second

func ResourceClusterConnection() *schema.Resource {
	return &schema.Resource{
		CreateContext: resourceClusterConnectionCreate,
		ReadContext: func(ctx context.Context, data *schema.ResourceData, i interface{}) diag.Diagnostics {
			err := resourceClusterConnectionRead(ctx, data, i)
			switch {
			case err == nil:
				return nil
			case errors.Is(err, errClusterDeleting):
				return diag.Diagnostics{{
					Severity: diag.Warning,
					Summary:  fmt.Sprintf("The delete of cluster %d of cluster connection %s is in progress", data.Get("cluster_id").(int), data.Id()),
					Detail:   "Terraform keeps the connection in the state until the delete of the cluster is complete.",
				}}
			case errors.Is(err, errClusterDeleted):
				w := diag.Diagnostics{{
					Severity: diag.Warning,
					Summary:  fmt.Sprintf("Cluster %d of cluster connection %s is deleted", data.Get("cluster_id").(int), data.Id()),
					Detail: "Terraform removed the connection from the state, but did not delete the connection. " +
						"If another cluster uses the same network, the connection can still exist. " +
						"To manage it, set cluster_id and datacenter in the configuration to that cluster and its datacenter, " +
						"and then import the connection by its ID. Or delete it through that cluster.",
				}}
				data.SetId("")
				return w
			case errors.Is(err, errNotFound):
				data.SetId("")
				return nil
			default:
				return diagerr.Errorf(err, "Cannot read cluster connection %s", data.Id())
			}
		},
		UpdateContext: resourceClusterConnectionUpdate,
		DeleteContext: resourceClusterConnectionDelete,

		Importer: &schema.ResourceImporter{
			StateContext: func(ctx context.Context, data *schema.ResourceData, i interface{}) ([]*schema.ResourceData, error) {
				err := resourceClusterConnectionRead(ctx, data, i)
				if err != nil {
					return nil, err
				}
				if err := checkConnectionType(data.Get("type").(string)); err != nil {
					return nil, err
				}
				return []*schema.ResourceData{data}, nil
			},
		},

		CustomizeDiff: customdiff.All(
			checkDatacenter,
			// A PUT makes new cloud objects with a new external ID.
			customdiff.ComputedIf("external_id", func(_ context.Context, d *schema.ResourceDiff, _ any) bool {
				return d.Id() != "" && usesPUT(d)
			}),
		),

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(clusterConnectionRetryTimeout),
			Update: schema.DefaultTimeout(clusterConnectionRetryTimeout),
			Delete: schema.DefaultTimeout(clusterConnectionDeleteTimeout),
		},

		Schema: map[string]*schema.Schema{
			"id": {
				Description: "Cluster connection ID",
				Computed:    true,
				Type:        schema.TypeString,
			},
			"name": {
				Description: "Cluster Connection Name",
				Optional:    true,
				Type:        schema.TypeString,
			},
			"cluster_id": {
				Description: "Cluster ID. Changing it replaces the connection.",
				Required:    true,
				ForceNew:    true,
				Type:        schema.TypeInt,
			},
			"datacenter": {
				Description: "Cluster datacenter name",
				Required:    true,
				ForceNew:    true,
				Type:        schema.TypeString,
			},
			"cidrlist": {
				Description: "List of CIDRs to route to the cluster connection",
				Required:    true,
				Type:        schema.TypeList,
				Elem: &schema.Schema{
					Type: schema.TypeString,
				},
			},
			"type": {
				Description: "Connection Type: `AWS_TGW_ATTACHMENT`, `AWS_VPC_PEERING` or `GCP_VPC_PEERING`. " +
					"Changing it replaces the connection. `AWS_PRIVATE_LINK` and " +
					"`GCP_PRIVATE_SERVICE_CONNECT` are not supported by this resource.",
				Required:         true,
				ForceNew:         true,
				Type:             schema.TypeString,
				ValidateDiagFunc: validateConnectionType,
			},
			"status": {
				Description: "The connection status: `ACTIVE` or `INACTIVE`. A connection with `INACTIVE` is " +
					"created as active and then turned off. If the API sets the status to `FAILED`, the next apply " +
					"makes the connection again, with new cloud resources and a new `external_id`.",
				Optional:         true,
				Default:          "ACTIVE",
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringInSlice([]string{"ACTIVE", "INACTIVE"}, false)),
				Type:             schema.TypeString,
			},
			"external_id": {
				Description: "ID of the cloud resource that represents connection",
				Computed:    true,
				Type:        schema.TypeString,
			},
			"data": {
				Description: "Connection Data. A change updates the connection in place. The connection gets new " +
					"cloud resources and a new `external_id`, as a new connection does. When an `AWS_VPC_PEERING` " +
					"connection does not set `customervpcregion`, a new connection uses the region of the cluster, and " +
					"an existing connection keeps its region. To move a peering to another region, set " +
					"`customervpcregion` to that region.",
				Required: true,
				Type:     schema.TypeMap,
				ValidateDiagFunc: func(i interface{}, s cty.Path) diag.Diagnostics {
					nonLowerCasedKeys := make([]string, 0)
					for k := range i.(map[string]interface{}) {
						if k != strings.ToLower(k) {
							nonLowerCasedKeys = append(nonLowerCasedKeys, k)
						}
					}
					if len(nonLowerCasedKeys) > 0 {
						return diag.Errorf("data keys must be lowercase: %s", strings.Join(nonLowerCasedKeys, ","))
					}
					return nil
				},
				DiffSuppressFunc: suppressAPIData,
				Elem: &schema.Schema{
					Required: true,
					Type:     schema.TypeString,
				},
			},
		},
	}
}

// apiDataKeys are the data keys that the API keeps for each type. The API
// refuses other keys in a create, but ignores them in a PUT. Keep the list
// the same as the user keys of these types in allowedFieldsByConnectionType
// of the API (siren, restapi/cluster_connection_data.go).
var apiDataKeys = map[string][]string{
	"AWS_TGW_ATTACHMENT": {"ramarn", "tgwid"},
	"AWS_VPC_PEERING":    {"customeraccountid", "customervpcid", "customervpcregion"},
	"GCP_VPC_PEERING":    {"customernetworkid"},
}

type changeGetter interface {
	Get(string) any
	GetChange(string) (any, any)
}

// dataChanged reports whether the configured data differs from the data that
// the API keeps. Data that the API does not keep must not count as a change,
// because the change would come back on every plan:
//   - a key that is not in apiDataKeys, or a key with an empty value: the API
//     does not keep them.
//   - customervpcregion of an AWS VPC peering that the configuration does not
//     set: the API sets the region of the cluster.
func dataChanged(d changeGetter) bool {
	o, n := d.GetChange("data")
	connType := d.Get("type").(string)
	oldData, newData := apiData(connType, o), apiData(connType, n)
	if _, ok := newData["customervpcregion"]; !ok {
		delete(oldData, "customervpcregion")
	}
	return !maps.Equal(oldData, newData)
}

// apiData returns the keys of data that the API keeps for connType.
func apiData(connType string, data any) map[string]any {
	out := map[string]any{}
	for k, v := range data.(map[string]any) {
		if v != "" && slices.Contains(apiDataKeys[connType], k) {
			out[k] = v
		}
	}
	return out
}

// suppressAPIData is the DiffSuppressFunc of data. It suppresses the diff of
// all keys when no data that the API keeps changes (see dataChanged).
func suppressAPIData(k, _, _ string, d *schema.ResourceData) bool {
	// A create sends all data, and the API refuses a key that it does not
	// keep. Data that is unknown at plan reads as empty.
	config := d.GetRawConfig()
	if d.Id() == "" || config.IsNull() || !config.GetAttr("data").IsWhollyKnown() {
		return false
	}
	if k == "data.customervpcregion" && keepsRegion(d) {
		return true
	}
	return !dataChanged(d)
}

// keepsRegion reports whether d is an AWS VPC peering whose configuration
// does not set customervpcregion. Such a peering keeps its current region.
func keepsRegion(d changeGetter) bool {
	_, n := d.GetChange("data")
	region, _ := n.(map[string]any)["customervpcregion"].(string)
	return d.Get("type") == "AWS_VPC_PEERING" && region == ""
}

// putData returns the data for the PUT. The PUT replaces all data, and the API
// sets the region of the cluster for a peering without customervpcregion. So
// a peering that keeps its region sends its current region.
func putData(d changeGetter) map[string]string {
	o, n := d.GetChange("data")
	data := schemautils.ConvertMapToConcrete[string](n.(map[string]any))
	if region, _ := o.(map[string]any)["customervpcregion"].(string); region != "" && keepsRegion(d) {
		data["customervpcregion"] = region
	}
	return data
}

func resourceClusterConnectionCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	var (
		c                       = meta.(*scylla.Client)
		dcName                  = d.Get("datacenter").(string)
		cidrListVal, cidrListOK = d.GetOk("cidrlist")
		clusterID               = d.Get("cluster_id").(int)
		r                       = &model.ClusterConnectionCreateRequest{
			Name: d.Get("name").(string),
			Data: schemautils.ConvertMapToConcrete[string](d.Get("data").(map[string]interface{})),
			Type: d.Get("type").(string),
		}
		p *scylla.CloudProvider
	)

	const failed = "Cannot create a cluster connection for cluster %d"

	dcs, err := c.ListDataCenters(ctx, int64(clusterID))
	if err != nil {
		return diagerr.Errorf(err, failed, clusterID)
	}

	dc := findDatacenter(dcs, dcName)
	if dc == nil {
		return diagerr.WithAction(fmt.Errorf("the cluster has no datacenter %q", dcName),
			`Set "datacenter" to the name of a datacenter of the cluster.`, failed, clusterID)
	}
	r.ClusterDCID = dc.ID
	p = c.Meta.ProviderByID(dc.CloudProviderID)
	if p == nil {
		return diagerr.WithAction(fmt.Errorf("the provider does not know cloud provider ID %d of the datacenter", dc.CloudProviderID),
			diagerr.Support, failed, clusterID)
	}

	if !cidrListOK || len(cidrListVal.([]any)) == 0 {
		return diagerr.WithAction(errors.New(`"cidrlist" is empty`),
			`Set "cidrlist" to 1 or more CIDR blocks.`, failed, clusterID)
	}

	r.CIDRList, err = schemautils.ConvertListToConcrete[string](cidrListVal)
	if err != nil {
		return diagerr.Internal(err)
	}

	connID, err := c.CreateClusterConnection(ctx, int64(clusterID), r)
	if err != nil {
		return diagerr.Errorf(err, failed, clusterID)
	}
	d.SetId(strconv.FormatInt(connID, 10))

	const notReady = "Cluster connection %d of cluster %d is not ready"
	err = waitForClusterConnection(ctx, c, int64(clusterID), connID, "ACTIVE")
	if err != nil {
		return diagerr.Errorf(err, notReady, connID, clusterID)
	}
	// The API creates every connection as active. Turn it off when the
	// configuration asks for it.
	if status := d.Get("status").(string); status != "ACTIVE" {
		err = updateClusterConnection(ctx, c, int64(clusterID), connID, &model.ClusterConnectionUpdateRequest{
			Name:     r.Name,
			CIDRList: r.CIDRList,
			Status:   status,
		})
		if err != nil {
			return diagerr.Errorf(err, "Cannot set the status of cluster connection %d of cluster %d to %s", connID, clusterID, status)
		}
	}
	conn, err := c.GetClusterConnection(ctx, int64(clusterID), connID)
	if err != nil {
		return diagerr.Errorf(err, notReady, connID, clusterID)
	}
	s := schemautils.NewSetter(d)
	s.Set("external_id", conn.ExternalID)
	s.Set("status", conn.Status)
	return diagerr.Internal(s.Err())
}

// findDatacenter returns the datacenter of dcs with the name name, in any
// letter case, or nil.
func findDatacenter(dcs []model.Datacenter, name string) *model.Datacenter {
	for i := range dcs {
		if strings.EqualFold(dcs[i].Name, name) {
			return &dcs[i]
		}
	}
	return nil
}

// checkDatacenter checks that the cluster has the configured datacenter. It
// checks only a new connection. A change of cluster_id or datacenter
// replaces the connection, and Terraform plans the new connection again as a
// create. It does no check when the plan does not know cluster_id or
// datacenter, for example for a cluster that the apply creates. Unit tests
// that plan without a client get no check.
func checkDatacenter(ctx context.Context, d *schema.ResourceDiff, meta any) error {
	c, _ := meta.(*scylla.Client)
	config := d.GetRawConfig()
	if c == nil || config.IsNull() || !config.IsKnown() || d.Id() != "" {
		return nil
	}

	clusterIDVal, dcNameVal := config.GetAttr("cluster_id"), config.GetAttr("datacenter")
	if !clusterIDVal.IsKnown() || clusterIDVal.IsNull() || !dcNameVal.IsKnown() || dcNameVal.IsNull() {
		return nil
	}
	clusterID, _ := clusterIDVal.AsBigFloat().Int64()
	dcName := dcNameVal.AsString()

	dcs, err := c.ListDataCenters(ctx, clusterID)
	if err != nil {
		return fmt.Errorf("cannot read the datacenters of cluster %d: %w", clusterID, err)
	}

	if findDatacenter(dcs, dcName) != nil {
		return nil
	}
	names := make([]string, 0, len(dcs))
	for _, dc := range dcs {
		names = append(names, dc.Name)
	}
	return fmt.Errorf("unknown datacenter %q for cluster %d, expected one of: %s", dcName, clusterID, strings.Join(names, ", "))
}

// connectionTypes are the types that the resource supports.
var connectionTypes = []string{"AWS_TGW_ATTACHMENT", "AWS_VPC_PEERING", "GCP_VPC_PEERING"}

// privateConnectionTypes are the types that the API has and the resource does
// not support.
var privateConnectionTypes = []string{"AWS_PRIVATE_LINK", "GCP_PRIVATE_SERVICE_CONNECT"}

func checkConnectionType(connType string) error {
	switch {
	case slices.Contains(privateConnectionTypes, connType):
		return fmt.Errorf("type %q is not supported by scylladbcloud_cluster_connection", connType)
	case !slices.Contains(connectionTypes, connType):
		return fmt.Errorf("unknown type %q, expected one of: %s", connType, strings.Join(connectionTypes, ", "))
	}
	return nil
}

// validateConnectionType adds the supported types to the error for a private
// type. The import does not add them, because the user cannot change the type
// of a connection that exists.
func validateConnectionType(v any, _ cty.Path) diag.Diagnostics {
	connType, _ := v.(string)
	err := checkConnectionType(connType)
	if slices.Contains(privateConnectionTypes, connType) {
		err = fmt.Errorf("%w, expected one of: %s", err, strings.Join(connectionTypes, ", "))
	}
	return diag.FromErr(err)
}

var (
	errNotFound = errors.New("not found")

	// errClusterDeleted and errClusterDeleting do not show that the
	// connection is gone. A cluster delete keeps the connections of a network
	// region that another cluster uses, and of a region whose delete failed.
	errClusterDeleted  = errors.New("cluster is deleted")
	errClusterDeleting = errors.New("cluster delete is in progress")
)

func resourceClusterConnectionRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	var (
		c         = meta.(*scylla.Client)
		connIDStr = d.Id()
		dc        *model.Datacenter
	)

	if connIDStr == "" {
		return nil
	}

	connectionID, err := strconv.ParseInt(connIDStr, 10, 64)
	if err != nil {
		return diagerr.Config(fmt.Errorf("cluster connection ID %q is not a number: import the cluster connection with its numeric ID", connIDStr))
	}

	clusterID := int64(d.Get("cluster_id").(int))

	cluster, connection, err := findConnection(ctx, c, clusterID, connectionID)
	if err != nil {
		return err
	}

	for id := range cluster.Datacenters {
		if cluster.Datacenters[id].ID == connection.ClusterDCID {
			dc = &cluster.Datacenters[id]
			break
		}
	}

	if dc == nil {
		return errors.Join(errNotFound, errors.New("error reading cluster datacenter"))
	}

	s := schemautils.NewSetter(d)
	s.Set("datacenter", dc.Name)
	s.Set("external_id", connection.ExternalID)
	s.Set("cluster_id", connection.ClusterID)
	s.Set("cidrlist", connection.CIDRList)
	s.Set("name", connection.Name)
	s.Set("data", schemautils.LowerCaseMapKeys(schemautils.ConvertMapFromConcrete(connection.Data)))
	s.Set("type", connection.Type)
	s.Set("status", connection.Status)
	if err := s.Err(); err != nil {
		return err
	}
	d.SetId(strconv.FormatInt(connection.ID, 10))
	return nil
}

func resourceClusterConnectionUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	var (
		c           = meta.(*scylla.Client)
		clusterID   = d.Get("cluster_id").(int)
		cidrListVal = d.Get("cidrlist").([]interface{})
	)
	connID, diags := diagerr.ParseID(d.Id(), "cluster connection")
	if diags != nil {
		return diags
	}

	cidrlist, err := schemautils.ConvertListToConcrete[string](cidrListVal)
	if err != nil {
		return diagerr.Internal(err)
	}

	name, status := d.Get("name").(string), d.Get("status").(string)
	if usesPUT(d) {
		err = recreateClusterConnection(ctx, c, int64(clusterID), connID, &model.ClusterConnectionRecreateRequest{
			Name:     name,
			CIDRList: cidrlist,
			Data:     putData(d),
			Status:   status,
		})
	} else {
		err = updateClusterConnection(ctx, c, int64(clusterID), connID, &model.ClusterConnectionUpdateRequest{
			Name:     name,
			CIDRList: cidrlist,
			Status:   status,
		})
	}

	const failed = "Cannot update cluster connection %d of cluster %d"
	if err != nil {
		return diagerr.Errorf(err, failed, connID, clusterID)
	}

	conn, err := c.GetClusterConnection(ctx, int64(clusterID), connID)
	if err != nil {
		return diagerr.Errorf(err, failed, connID, clusterID)
	}
	return diagerr.Internal(schemautils.Set(d, "external_id", conn.ExternalID))
}

func resourceClusterConnectionDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	var (
		c         = meta.(*scylla.Client)
		clusterID = d.Get("cluster_id").(int)
	)

	if d.Id() == "" {
		return nil
	}

	connID, diags := diagerr.ParseID(d.Id(), "cluster connection")
	if diags != nil {
		return diags
	}

	const failed = "Cannot delete cluster connection %d of cluster %d"
	if err := c.DeleteClusterConnection(ctx, int64(clusterID), connID); err != nil {
		if scylla.IsClusterConnectionDeletedErr(err) {
			return nil // cluster was already deleted
		}
		return diagerr.Errorf(err, failed, connID, clusterID)
	}
	if err := waitForClusterConnection(ctx, c, int64(clusterID), connID, "DELETED"); err != nil {
		return diagerr.Errorf(err, failed, connID, clusterID)
	}
	return nil
}

// updateClusterConnection sends the update and waits until the connection has
// the status of req.
func updateClusterConnection(ctx context.Context, c *scylla.Client, clusterID, connID int64, req *model.ClusterConnectionUpdateRequest) error {
	if err := c.UpdateClusterConnections(ctx, clusterID, connID, req); err != nil {
		return err
	}
	return waitForClusterConnection(ctx, c, clusterID, connID, req.Status)
}

// usesPUT reports whether the update of d sends a PUT and not a PATCH. Only a
// PUT changes the data. The API refuses a PATCH of a FAILED connection, for
// example after a failed PUT, but a PUT makes it again.
func usesPUT(d changeGetter) bool {
	oldStatus, _ := d.GetChange("status")
	return dataChanged(d) || oldStatus == "FAILED"
}

// recreateClusterConnection sends the PUT and waits until its cluster request
// is complete. The API sets the requested status before the request ends.
func recreateClusterConnection(ctx context.Context, c *scylla.Client, clusterID, connID int64, req *model.ClusterConnectionRecreateRequest) error {
	requestID, err := c.RecreateConnection(ctx, clusterID, connID, req)
	if err != nil {
		return err
	}
	return c.AwaitClusterRequest(ctx, requestID)
}

// connectionPendingStatuses returns the statuses that a connection can have
// on its way to target. Until a status change takes effect, the API can still
// return the other one of ACTIVE and INACTIVE.
func connectionPendingStatuses(target string) []string {
	pending := []string{"PENDING", "INIT", "DELETING"}
	switch target {
	case "ACTIVE":
		pending = append(pending, "INACTIVE")
	case "INACTIVE":
		pending = append(pending, "ACTIVE")
	}
	return pending
}

func waitForClusterConnection(ctx context.Context, c *scylla.Client, clusterID, connectionID int64, targetStatus string) error {
	stateConf := &retry.StateChangeConf{
		Pending: connectionPendingStatuses(targetStatus),
		Target:  []string{targetStatus},
		Refresh: func() (interface{}, string, error) {
			conn, err := c.GetClusterConnection(context.Background(), clusterID, connectionID)
			switch {
			case err == nil:
				return 0, conn.Status, nil
			case scylla.IsNotFound(err), scylla.IsClusterConnectionDeletedErr(err):
				return 0, "DELETED", nil
			default:
				return nil, "", err
			}
		},
		Delay:   clusterConnectionRetryDelay,
		Timeout: clusterConnectionRetryTimeout,
	}

	_, err := stateConf.WaitForStateContext(ctx)
	if err != nil {
		return fmt.Errorf("the connection did not get the status %s: %w", targetStatus, err)
	}
	return nil
}

func findConnection(ctx context.Context, c *scylla.Client, clusterID, connectionID int64) (cluster *model.Cluster, connection *model.ClusterConnection, err error) {
	if clusterID != 0 {
		cluster, err = c.GetCluster(ctx, clusterID)
		state := scylla.ClusterDeleteStateOf(cluster, err)
		switch {
		// A 404 of the cluster also removes the connection. ClusterDeleteStateOf
		// does not count a 404, because the cluster reads keep a cluster on it.
		case state == scylla.ClusterDeleted || scylla.IsNotFound(err):
			return nil, nil, fmt.Errorf("%w: cluster %d", errClusterDeleted, clusterID)
		case state == scylla.ClusterDeleting:
			return nil, nil, fmt.Errorf("%w: cluster %d", errClusterDeleting, clusterID)
		case err != nil:
			return nil, nil, fmt.Errorf("cannot read cluster %d: %w", clusterID, err)
		}

		connection, err = c.GetClusterConnection(ctx, cluster.ID, connectionID)
		switch {
		case err == nil:
			return cluster, connection, nil
		case scylla.IsNotFound(err) || scylla.IsClusterConnectionDeletedErr(err):
			return nil, nil, errNotFound
		default:
			return nil, nil, err
		}
	}
	clusters, unreadable, err := c.ListClusters(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot read the clusters of the account: %w", err)
	}

	// noDC holds the IDs of the clusters that may have the connection but have
	// no ACTIVE datacenter, so they cannot be read.
	var noDC []int64
	for i := range clusters {
		// The API counts only ACTIVE datacenters, and it can fail the lookup
		// in a cluster without one instead of reporting that it found none.
		if clusters[i].DCCount == 0 {
			noDC = append(noDC, clusters[i].ID)
			continue
		}

		id := clusters[i].ID
		connection, err = c.GetClusterConnection(ctx, id, connectionID)
		if err == nil {
			// Repopulate cluster with detailed information
			cluster, err = c.GetCluster(ctx, id)
			if err != nil {
				return nil, nil, fmt.Errorf("cannot read cluster %d: %w", id, err)
			}
			return cluster, connection, nil
		}
		if !scylla.IsNotFound(err) && !scylla.IsClusterConnectionDeletedErr(err) {
			return nil, nil, fmt.Errorf("cannot read the connection in cluster %d: %w", id, err)
		}
	}

	// Not errNotFound: the import would report a missing connection after an
	// incomplete search.
	if skipped := skippedClusters(noDC, unreadable); skipped != "" {
		return nil, nil, fmt.Errorf("the provider did not find the connection, but it cannot read clusters that can have it (%s)", skipped)
	}

	return nil, nil, errNotFound
}

// skippedClusters lists the clusters that a lookup could not read, or returns
// "" when it read them all. It names the clusters without an ACTIVE
// datacenter, and counts the entries the API could not read, as the list has
// no ID for them. The VPC peering lookups use the same words.
func skippedClusters(noDC []int64, unreadable int) string {
	var parts []string

	if len(noDC) > 0 {
		ids := make([]string, 0, len(noDC))
		for _, id := range noDC {
			ids = append(ids, strconv.FormatInt(id, 10))
		}
		parts = append(parts, "without an ACTIVE datacenter: "+strings.Join(ids, ", "))
	}

	if unreadable > 0 {
		parts = append(parts, fmt.Sprintf("entries the API could not read: %d", unreadable))
	}

	return strings.Join(parts, "; ")
}
