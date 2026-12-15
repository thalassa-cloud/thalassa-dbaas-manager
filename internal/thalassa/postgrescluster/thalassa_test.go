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
		fetched    map[string]string
		wantUpdate bool
	}{
		{
			name: "unset matches unset",
		},
		{
			name:    "nil matches empty",
			fetched: map[string]string{},
		},
		{
			name:    "same parameters",
			desired: map[string]string{"shared_buffers": "256MB", "work_mem": "4MB"},
			fetched: map[string]string{"work_mem": "4MB", "shared_buffers": "256MB"},
		},
		{
			name:       "value changed",
			desired:    map[string]string{"shared_buffers": "512MB"},
			fetched:    map[string]string{"shared_buffers": "256MB"},
			wantUpdate: true,
		},
		{
			name:       "parameter added",
			desired:    map[string]string{"shared_buffers": "256MB", "work_mem": "4MB"},
			fetched:    map[string]string{"shared_buffers": "256MB"},
			wantUpdate: true,
		},
		{
			name:       "parameter removed",
			desired:    map[string]string{"shared_buffers": "256MB"},
			fetched:    map[string]string{"shared_buffers": "256MB", "work_mem": "4MB"},
			wantUpdate: true,
		},
		{
			name:       "all parameters cleared",
			fetched:    map[string]string{"shared_buffers": "256MB"},
			wantUpdate: true,
		},
		{
			name:       "parameters set on empty cluster",
			desired:    map[string]string{"shared_buffers": "256MB"},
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

func TestRequiresUpdateInstanceType(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		desiredID    string
		fetchedID    string
		fetchedIsNil bool
		wantUpdate   bool
	}{
		{
			name:      "same instance type",
			desiredID: "db-pgp-micro",
			fetchedID: "db-pgp-micro",
		},
		{
			name:       "instance type changed",
			desiredID:  "db-pgp-medium",
			fetchedID:  "db-pgp-micro",
			wantUpdate: true,
		},
		{
			name:         "instance type set when cluster has none",
			desiredID:    "db-pgp-micro",
			fetchedIsNil: true,
			wantUpdate:   true,
		},
		{
			name:      "empty desired does not update",
			fetchedID: "db-pgp-micro",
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

			fetched := &dbaas.DbCluster{
				Name:             "pg",
				Description:      "db",
				Replicas:         1,
				AllocatedStorage: 20,
			}
			if !tt.fetchedIsNil {
				fetched.DatabaseInstanceType = &dbaas.DatabaseInstanceType{Identity: tt.fetchedID}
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

	req := h.specToUpdateRequest(pg, nil, "", "")
	require.NotNil(t, req.DatabaseInstanceTypeIdentity)
	require.Equal(t, "db-pgp-medium", *req.DatabaseInstanceTypeIdentity)

	pg.Spec.InstanceType.ID = ""
	req = h.specToUpdateRequest(pg, nil, "", "")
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
			require.Equal(t, uint64(tt.desiredGB), h.specToUpdateRequest(pg, nil, "", "").AllocatedStorage)
		})
	}
}
