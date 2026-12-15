package postgrescluster

import (
	"k8s.io/apimachinery/pkg/api/equality"

	"github.com/thalassa-cloud/client-go/dbaas"

	dbaasv1 "github.com/thalassa-cloud/thalassa-dbaas-manager/api/v1"
	helpers "github.com/thalassa-cloud/thalassa-dbaas-manager/internal/thalassa/helpers"
)

func (h *Handler) specToPostgresInitDb(in *dbaasv1.PostgresInitDbSpec) *dbaas.PostgresInitDb {
	if in == nil {
		return nil
	}
	return &dbaas.PostgresInitDb{
		DataChecksums: in.DataChecksums,
		Encoding:      in.Encoding,
		Locale:        in.Locale,
		LcCollate:     in.LocaleCollate,
		LcCtype:       in.LocaleCType,
	}
}

func (h *Handler) specToCreateRequest(pg *dbaasv1.PostgresCluster, subnetIdentity string, sgIdentities []string, engineVersion string, objectStoreID string, restoreBackupID string) dbaas.CreateDbClusterRequest {
	req := dbaas.CreateDbClusterRequest{
		Name:                         helpers.EffectiveName(pg.Name, pg.Spec.Metadata),
		Description:                  pg.Spec.Description,
		Labels:                       helpers.EffectiveLabelsDbaas(pg.Spec.Metadata),
		SubnetIdentity:               subnetIdentity,
		SecurityGroupAttachments:     sgIdentities,
		DeleteProtection:             pg.Spec.DeleteProtection,
		Engine:                       dbaas.DbClusterDatabaseEnginePostgres,
		EngineVersion:                engineVersion,
		Parameters:                   pg.Spec.Parameters,
		AllocatedStorage:             uint64(pg.Spec.StorageGB),
		VolumeTypeClassIdentity:      pg.Spec.VolumeTypeClassId,
		DatabaseInstanceTypeIdentity: pg.Spec.InstanceType.ID,
		Replicas:                     int(pg.Spec.Instances),
	}
	if objectStoreID != "" {
		id := objectStoreID
		req.DbObjectStoreIdentity = &id
	}
	if pg.Spec.MaintenanceDay != nil {
		d := uint(*pg.Spec.MaintenanceDay)
		req.MaintenanceDay = &d
	}
	if pg.Spec.MaintenanceStartAt != nil {
		s := uint(*pg.Spec.MaintenanceStartAt)
		req.MaintenanceStartAt = &s
	}
	if restoreBackupID == "" {
		req.PostgresInitDb = h.specToPostgresInitDb(pg.Spec.InitDb)
		return req
	}
	applyRestoreFields(&req, effectiveRestoreSpec(pg), restoreBackupID)
	return req
}

func (h *Handler) specToUpdateRequest(pg *dbaasv1.PostgresCluster, sgIdentities []string, objectStoreID string) dbaas.UpdateDbClusterRequest {
	req := dbaas.UpdateDbClusterRequest{
		Name:                     helpers.EffectiveName(pg.Name, pg.Spec.Metadata),
		Description:              pg.Spec.Description,
		Labels:                   dbaas.Labels(helpers.EffectiveLabelsDbaas(pg.Spec.Metadata)),
		Annotations:              dbaas.Annotations(helpers.EffectiveAnnotationsDbaas(pg.Spec.Metadata)),
		SecurityGroupAttachments: sgIdentities,
		DeleteProtection:         pg.Spec.DeleteProtection,
		Parameters:               pg.Spec.Parameters,
		AllocatedStorage:         uint64(pg.Spec.StorageGB),
		Replicas:                 int(pg.Spec.Instances),
	}
	if id := pg.Spec.InstanceType.ID; id != "" {
		req.DatabaseInstanceTypeIdentity = &id
	}
	if objectStoreID != "" {
		id := objectStoreID
		req.DbObjectStoreIdentity = &id
	}
	if pg.Spec.MaintenanceDay != nil {
		d := uint(*pg.Spec.MaintenanceDay)
		req.MaintenanceDay = &d
	}
	if pg.Spec.MaintenanceStartAt != nil {
		s := uint(*pg.Spec.MaintenanceStartAt)
		req.MaintenanceStartAt = &s
	}
	return req
}

func instanceTypeSpecDrift(specID, applied string) bool {
	if specID == "" {
		return false
	}
	return specID != applied
}

// seedAppliedInstanceType records spec.instanceType.id for a cluster that predates
// status.appliedInstanceType. The API returns a resolved type, so comparing that
// object to the spec id never converges.
func seedAppliedInstanceType(pg *dbaasv1.PostgresCluster) {
	if pg == nil || pg.Status.ResourceID == "" || pg.Status.AppliedInstanceType != "" || pg.Spec.InstanceType.ID == "" {
		return
	}
	pg.Status.AppliedInstanceType = pg.Spec.InstanceType.ID
}

func parameterSpecDrift(spec, applied map[string]string) bool {
	return !equality.Semantic.DeepEqual(spec, applied)
}

// seedAppliedParameters records spec.parameters for a cluster that predates
// status.appliedParameters. The Thalassa API may return normalized values, so
// an empty status must not be treated as drift.
func seedAppliedParameters(pg *dbaasv1.PostgresCluster) {
	if pg == nil || pg.Status.ResourceID == "" || pg.Status.AppliedParameters != nil || len(pg.Spec.Parameters) == 0 {
		return
	}
	pg.Status.AppliedParameters = cloneStringMap(pg.Spec.Parameters)
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func dbClusterObjectStoreIdentity(c *dbaas.DbCluster) string {
	if c == nil || c.DbObjectStore == nil {
		return ""
	}
	return c.DbObjectStore.Identity
}

func dbObjectStoreSpecDrift(desiredIdentity, fetchedIdentity string) bool {
	if desiredIdentity == fetchedIdentity {
		return false
	}
	if desiredIdentity == "" && fetchedIdentity != "" {
		return false
	}
	return true
}

func (h *Handler) requiresUpdate(pg *dbaasv1.PostgresCluster, fetched *dbaas.DbCluster, sgIdentities []string, objectStoreID string) bool {
	return h.updateReason(pg, fetched, sgIdentities, objectStoreID) != ""
}

func (h *Handler) updateReason(pg *dbaasv1.PostgresCluster, fetched *dbaas.DbCluster, sgIdentities []string, objectStoreID string) string {
	if helpers.EffectiveName(pg.Name, pg.Spec.Metadata) != fetched.Name {
		return "name"
	}
	if pg.Spec.Description != fetched.Description {
		return "description"
	}
	if pg.Spec.DeleteProtection != fetched.DeleteProtection {
		return "deleteProtection"
	}
	if int(pg.Spec.Instances) != fetched.Replicas {
		return "instances"
	}
	if uint64(pg.Spec.StorageGB) != fetched.AllocatedStorage {
		return "storage"
	}
	if instanceTypeSpecDrift(pg.Spec.InstanceType.ID, pg.Status.AppliedInstanceType) {
		return "instanceType"
	}
	if parameterSpecDrift(pg.Spec.Parameters, pg.Status.AppliedParameters) {
		return "parameters"
	}
	if dbObjectStoreSpecDrift(objectStoreID, dbClusterObjectStoreIdentity(fetched)) {
		return "objectStore"
	}
	fetchedIDs := make([]string, 0, len(fetched.SecurityGroups))
	for _, sg := range fetched.SecurityGroups {
		fetchedIDs = append(fetchedIDs, sg.Identity)
	}
	if !equality.Semantic.DeepEqual(sgIdentities, fetchedIDs) {
		return "securityGroups"
	}
	return ""
}
