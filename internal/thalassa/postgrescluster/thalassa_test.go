package postgrescluster

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/thalassa-cloud/client-go/dbaas"

	dbaasv1 "github.com/thalassa-cloud/thalassa-dbaas-manager/api/v1"
)

func TestRequiresUpdateParameters(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		desired    map[string]string
		applied    map[string]string
		fetched    map[string]string
		wantUpdate bool
	}{
		{
			name: "unset matches unset",
		},
		{
			name:    "nil matches empty applied",
			applied: map[string]string{},
		},
		{
			name:    "same parameters",
			desired: map[string]string{"shared_buffers": "256MB", "work_mem": "4MB"},
			applied: map[string]string{"work_mem": "4MB", "shared_buffers": "256MB"},
			fetched: map[string]string{"shared_buffers": "16384", "work_mem": "4096", "max_connections": "100"},
		},
		{
			name:       "value changed",
			desired:    map[string]string{"shared_buffers": "512MB"},
			applied:    map[string]string{"shared_buffers": "256MB"},
			wantUpdate: true,
		},
		{
			name:       "parameter added",
			desired:    map[string]string{"shared_buffers": "256MB", "work_mem": "4MB"},
			applied:    map[string]string{"shared_buffers": "256MB"},
			wantUpdate: true,
		},
		{
			name:       "parameter removed",
			desired:    map[string]string{"shared_buffers": "256MB"},
			applied:    map[string]string{"shared_buffers": "256MB", "work_mem": "4MB"},
			wantUpdate: true,
		},
		{
			name:       "all parameters cleared",
			applied:    map[string]string{"shared_buffers": "256MB"},
			wantUpdate: true,
		},
		{
			name:       "parameters not yet applied",
			desired:    map[string]string{"shared_buffers": "256MB"},
			fetched:    map[string]string{"shared_buffers": "16384"},
			wantUpdate: true,
		},
	}

	h := &Handler{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			pg := &dbaasv1.PostgresCluster{}
			pg.Name = "pg"
			pg.Spec.Description = "db"
			pg.Spec.Instances = 1
			pg.Spec.StorageGB = 20
			pg.Spec.Parameters = tt.desired
			pg.Status.AppliedParameters = tt.applied

			fetched := &dbaas.DbCluster{
				Name:             "pg",
				Description:      "db",
				Replicas:         1,
				AllocatedStorage: 20,
				Parameters:       tt.fetched,
			}

			require.Equal(t, tt.wantUpdate, h.requiresUpdate(pg, fetched, nil, ""))
		})
	}
}

func TestSeedAppliedParameters(t *testing.T) {
	t.Parallel()

	withParameters := &dbaasv1.PostgresCluster{}
	withParameters.Status.ResourceID = "db-1"
	withParameters.Spec.Parameters = map[string]string{"work_mem": "4MB"}
	seedAppliedParameters(withParameters)
	require.Equal(t, map[string]string{"work_mem": "4MB"}, withParameters.Status.AppliedParameters)

	alreadyRecorded := &dbaasv1.PostgresCluster{}
	alreadyRecorded.Status.ResourceID = "db-1"
	alreadyRecorded.Spec.Parameters = map[string]string{"work_mem": "8MB"}
	alreadyRecorded.Status.AppliedParameters = map[string]string{"work_mem": "4MB"}
	seedAppliedParameters(alreadyRecorded)
	require.Equal(t, map[string]string{"work_mem": "4MB"}, alreadyRecorded.Status.AppliedParameters)

	notCreated := &dbaasv1.PostgresCluster{}
	notCreated.Spec.Parameters = map[string]string{"work_mem": "4MB"}
	seedAppliedParameters(notCreated)
	require.Nil(t, notCreated.Status.AppliedParameters)

	instanceType := &dbaasv1.PostgresCluster{}
	instanceType.Status.ResourceID = "db-1"
	instanceType.Spec.InstanceType.ID = "db-pgp-small"
	seedAppliedInstanceType(instanceType)
	require.Equal(t, "db-pgp-small", instanceType.Status.AppliedInstanceType)

	instanceTypeChanged := &dbaasv1.PostgresCluster{}
	instanceTypeChanged.Status.ResourceID = "db-1"
	instanceTypeChanged.Spec.InstanceType.ID = "db-pgp-medium"
	instanceTypeChanged.Status.AppliedInstanceType = "db-pgp-small"
	seedAppliedInstanceType(instanceTypeChanged)
	require.Equal(t, "db-pgp-small", instanceTypeChanged.Status.AppliedInstanceType)
}

func TestRequiresUpdateInstanceType(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		desiredID    string
		appliedID    string
		fetchedID    string
		fetchedSlug  string
		fetchedIsNil bool
		wantUpdate   bool
	}{
		{
			name:      "same instance type",
			desiredID: "db-pgp-micro",
			appliedID: "db-pgp-micro",
			fetchedID: "dit-micro",
		},
		{
			name:        "returned type identity differs from spec id",
			desiredID:   "db-pgp-small",
			appliedID:   "db-pgp-small",
			fetchedID:   "dit-123",
			fetchedSlug: "pgp-small",
		},
		{
			name:       "instance type changed",
			desiredID:  "db-pgp-medium",
			appliedID:  "db-pgp-micro",
			fetchedID:  "dit-micro",
			wantUpdate: true,
		},
		{
			name:       "instance type not yet applied",
			desiredID:  "db-pgp-micro",
			fetchedID:  "dit-other",
			wantUpdate: true,
		},
		{
			name:      "empty desired does not update",
			fetchedID: "dit-micro",
		},
	}

	h := &Handler{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			pg := &dbaasv1.PostgresCluster{}
			pg.Name = "pg"
			pg.Spec.Description = "db"
			pg.Spec.Instances = 1
			pg.Spec.StorageGB = 20
			pg.Spec.InstanceType.ID = tt.desiredID
			pg.Status.AppliedInstanceType = tt.appliedID

			fetched := &dbaas.DbCluster{
				Name:             "pg",
				Description:      "db",
				Replicas:         1,
				AllocatedStorage: 20,
			}
			if !tt.fetchedIsNil {
				fetched.DatabaseInstanceType = &dbaas.DatabaseInstanceType{Identity: tt.fetchedID, Slug: tt.fetchedSlug}
			}

			require.Equal(t, tt.wantUpdate, h.requiresUpdate(pg, fetched, nil, ""))
		})
	}
}

func TestSpecToUpdateRequestInstanceType(t *testing.T) {
	t.Parallel()

	h := &Handler{}
	pg := &dbaasv1.PostgresCluster{}
	pg.Name = "pg"
	pg.Spec.InstanceType.ID = "db-pgp-medium"

	req := h.specToUpdateRequest(pg, nil, "")
	require.NotNil(t, req.DatabaseInstanceTypeIdentity)
	require.Equal(t, "db-pgp-medium", *req.DatabaseInstanceTypeIdentity)

	pg.Spec.InstanceType.ID = ""
	req = h.specToUpdateRequest(pg, nil, "")
	require.Nil(t, req.DatabaseInstanceTypeIdentity)
}

func TestRequiresUpdateStorageGB(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		desiredGB  int32
		fetchedGB  uint64
		wantUpdate bool
	}{
		{name: "same storage", desiredGB: 20, fetchedGB: 20},
		{name: "storage increased", desiredGB: 40, fetchedGB: 20, wantUpdate: true},
		{name: "storage decreased", desiredGB: 10, fetchedGB: 20, wantUpdate: true},
	}

	h := &Handler{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			pg := &dbaasv1.PostgresCluster{}
			pg.Name = "pg"
			pg.Spec.Description = "db"
			pg.Spec.Instances = 1
			pg.Spec.StorageGB = tt.desiredGB

			fetched := &dbaas.DbCluster{
				Name:             "pg",
				Description:      "db",
				Replicas:         1,
				AllocatedStorage: tt.fetchedGB,
			}

			require.Equal(t, tt.wantUpdate, h.requiresUpdate(pg, fetched, nil, ""))
			require.Equal(t, uint64(tt.desiredGB), h.specToUpdateRequest(pg, nil, "").AllocatedStorage)
		})
	}
}
