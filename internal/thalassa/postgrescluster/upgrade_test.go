package postgrescluster

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/thalassa-cloud/client-go/dbaas"

	dbaasv1 "github.com/thalassa-cloud/thalassa-dbaas-manager/api/v1"
)

func TestInMaintenanceWindow(t *testing.T) {
	t.Parallel()

	sundayTwoThirty := time.Date(2026, 12, 13, 2, 30, 0, 0, time.UTC)
	require.Equal(t, time.Sunday, sundayTwoThirty.Weekday())

	tests := []struct {
		name string
		now  time.Time
		day  int32
		hour int32
		want bool
	}{
		{name: "inside hour", now: sundayTwoThirty, day: 0, hour: 2, want: true},
		{name: "next hour", now: sundayTwoThirty.Add(time.Hour), day: 0, hour: 2},
		{name: "previous day", now: sundayTwoThirty.Add(-24 * time.Hour), day: 0, hour: 2},
		{name: "start of hour", now: time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC), day: 0, hour: 2, want: true},
		{name: "invalid hour", now: sundayTwoThirty, day: 0, hour: 24},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, inMaintenanceWindow(tt.now, tt.day, tt.hour))
		})
	}
}

func TestNextMaintenanceWindowStart(t *testing.T) {
	t.Parallel()

	sunday := time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC)
	require.Equal(t, sunday, nextMaintenanceWindowStart(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC), 0, 2))
	require.Equal(t, sunday.AddDate(0, 0, 7), nextMaintenanceWindowStart(time.Date(2026, 12, 13, 3, 30, 0, 0, time.UTC), 0, 2))
	require.Equal(t, sunday, nextMaintenanceWindowStart(time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC), 0, 2))
}

func TestMaintenanceWaitCapsAtReconcileInterval(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	require.Equal(t, upgradeReconcileCap, maintenanceWait(now, 0, 2))

	almost := time.Date(2026, 12, 13, 1, 58, 0, 0, time.UTC)
	wait := maintenanceWait(almost, 0, 2)
	require.Less(t, wait, 3*time.Minute)
	require.Greater(t, wait, time.Minute)
}

func TestUpgradePolicyDrift(t *testing.T) {
	t.Parallel()

	none := &dbaasv1.PostgresCluster{}
	platform := &dbaasv1.PostgresCluster{Spec: dbaasv1.PostgresClusterSpec{VersionUpgrade: &dbaasv1.PostgresClusterVersionUpgradeSpec{
		Mode:   dbaasv1.PostgresClusterVersionUpgradeModePlatform,
		Policy: dbaasv1.PostgresClusterVersionUpgradePolicyLatestPatch,
	}}}

	require.False(t, upgradePolicyDrift(none, ""))
	require.False(t, upgradePolicyDrift(none, dbaas.DbClusterAutoUpgradePolicyNone))
	require.True(t, upgradePolicyDrift(none, dbaas.DbClusterAutoUpgradePolicyLatestPatch))
	require.False(t, upgradePolicyDrift(platform, dbaas.DbClusterAutoUpgradePolicyLatestPatch))
	require.True(t, upgradePolicyDrift(platform, dbaas.DbClusterAutoUpgradePolicyLatestMinor))
	require.True(t, upgradePolicyDrift(platform, ""))
}

func TestMaintenanceFieldDrift(t *testing.T) {
	t.Parallel()

	day := int32(1)
	hour := uint(1)
	other := uint(2)
	require.False(t, maintenanceFieldDrift(nil, &hour))
	require.True(t, maintenanceFieldDrift(&day, nil))
	require.False(t, maintenanceFieldDrift(&day, &hour))
	require.True(t, maintenanceFieldDrift(&day, &other))
}

func TestDecideUpgrade(t *testing.T) {
	t.Parallel()

	sundayTwoThirty := time.Date(2026, 12, 13, 2, 30, 0, 0, time.UTC)
	day := int32(0)
	hour := int32(2)
	scheduledAt := time.Date(2026, 12, 20, 2, 0, 0, 0, time.UTC)

	tests := []struct {
		name       string
		in         upgradeInput
		wantApply  bool
		wantEngine string
		wantState  dbaasv1.PostgresClusterUpgradeState
		wantRecord bool
		wantDown   bool
	}{
		{
			name: "none ignores newer patch for the same spec",
			in: upgradeInput{
				mode: dbaasv1.PostgresClusterVersionUpgradeModeNone, specVersion: "16", appliedVersion: "16",
				resolvedVersion: "16.11", runningVersion: "16.10", clusterStatus: "ready",
			},
			wantState: dbaasv1.PostgresClusterUpgradeStateIdle,
		},
		{
			name: "none records applied version once",
			in: upgradeInput{
				mode: dbaasv1.PostgresClusterVersionUpgradeModeNone, specVersion: "16",
				resolvedVersion: "16.11", runningVersion: "16.10", clusterStatus: "ready",
			},
			wantState:  dbaasv1.PostgresClusterUpgradeStateIdle,
			wantRecord: true,
		},
		{
			name: "none applies a changed spec immediately",
			in: upgradeInput{
				mode: dbaasv1.PostgresClusterVersionUpgradeModeNone, specVersion: "17", appliedVersion: "16",
				resolvedVersion: "17.1", runningVersion: "16.10", clusterStatus: "ready",
			},
			wantApply: true, wantEngine: "17.1", wantState: dbaasv1.PostgresClusterUpgradeStateInProgress, wantRecord: true,
		},
		{
			name: "none records when the resolved version is unchanged",
			in: upgradeInput{
				mode: dbaasv1.PostgresClusterVersionUpgradeModeNone, specVersion: "16.10", appliedVersion: "16",
				resolvedVersion: "16.10", runningVersion: "16.10", clusterStatus: "ready",
			},
			wantState: dbaasv1.PostgresClusterUpgradeStateIdle, wantRecord: true,
		},
		{
			name: "none rejects a downgrade",
			in: upgradeInput{
				mode: dbaasv1.PostgresClusterVersionUpgradeModeNone, specVersion: "15", appliedVersion: "16",
				resolvedVersion: "15.8", runningVersion: "16.10", clusterStatus: "ready",
			},
			wantState: dbaasv1.PostgresClusterUpgradeStateIdle, wantDown: true,
		},
		{
			name: "none waits while the cluster is updating",
			in: upgradeInput{
				mode: dbaasv1.PostgresClusterVersionUpgradeModeNone, specVersion: "17", appliedVersion: "16",
				resolvedVersion: "17.1", runningVersion: "16.10", clusterStatus: "updating",
			},
			wantState: dbaasv1.PostgresClusterUpgradeStateInProgress,
		},
		{
			name: "operator waits outside the window",
			in: upgradeInput{
				now: sundayTwoThirty.Add(2 * time.Hour), mode: dbaasv1.PostgresClusterVersionUpgradeModeOperator,
				specVersion: "16", resolvedVersion: "16.11", runningVersion: "16.10", clusterStatus: "ready",
				maintenanceDay: &day, maintenanceStart: &hour,
			},
			wantState: dbaasv1.PostgresClusterUpgradeStateWaitingForWindow,
		},
		{
			name: "operator applies inside the window",
			in: upgradeInput{
				now: sundayTwoThirty, mode: dbaasv1.PostgresClusterVersionUpgradeModeOperator,
				specVersion: "16", resolvedVersion: "16.11", runningVersion: "16.10", clusterStatus: "ready",
				maintenanceDay: &day, maintenanceStart: &hour,
			},
			wantApply: true, wantEngine: "16.11", wantState: dbaasv1.PostgresClusterUpgradeStateInProgress, wantRecord: true,
		},
		{
			name: "operator waits until the cluster is ready",
			in: upgradeInput{
				now: sundayTwoThirty, mode: dbaasv1.PostgresClusterVersionUpgradeModeOperator,
				specVersion: "16", resolvedVersion: "16.11", runningVersion: "16.10", clusterStatus: "creating",
				maintenanceDay: &day, maintenanceStart: &hour,
			},
			wantState: dbaasv1.PostgresClusterUpgradeStateWaitingForWindow,
		},
		{
			name: "operator does not send a second upgrade while one is running",
			in: upgradeInput{
				now: sundayTwoThirty, mode: dbaasv1.PostgresClusterVersionUpgradeModeOperator,
				specVersion: "16", resolvedVersion: "16.11", runningVersion: "16.10", clusterStatus: "upgrading-minor-version",
				maintenanceDay: &day, maintenanceStart: &hour,
			},
			wantState: dbaasv1.PostgresClusterUpgradeStateInProgress,
		},
		{
			name: "operator rejects a downgrade",
			in: upgradeInput{
				now: sundayTwoThirty, mode: dbaasv1.PostgresClusterVersionUpgradeModeOperator,
				specVersion: "16.4", resolvedVersion: "16.4", runningVersion: "16.10", clusterStatus: "ready",
				maintenanceDay: &day, maintenanceStart: &hour,
			},
			wantState: dbaasv1.PostgresClusterUpgradeStateIdle, wantDown: true,
		},
		{
			name: "platform does not send an engine version",
			in: upgradeInput{
				mode: dbaasv1.PostgresClusterVersionUpgradeModePlatform, specVersion: "16",
				resolvedVersion: "16.11", runningVersion: "16.10", clusterStatus: "ready",
				scheduled: &scheduledUpgrade{targetVersion: "16.12", scheduledAt: scheduledAt},
			},
			wantState: dbaasv1.PostgresClusterUpgradeStateScheduled,
		},
		{
			name: "platform reports an upgrade in progress",
			in: upgradeInput{
				mode: dbaasv1.PostgresClusterVersionUpgradeModePlatform, clusterStatus: "ready",
				scheduled: &scheduledUpgrade{targetVersion: "16.12", scheduledAt: scheduledAt, inProgress: true},
			},
			wantState: dbaasv1.PostgresClusterUpgradeStateInProgress,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := decideUpgrade(tt.in)
			require.Equal(t, tt.wantApply, got.applyEngineVersion)
			require.Equal(t, tt.wantEngine, got.engineVersion)
			require.Equal(t, tt.wantState, got.state)
			require.Equal(t, tt.wantRecord, got.recordApplied)
			require.Equal(t, tt.wantDown, got.downgrade)
			if tt.in.scheduled != nil && tt.in.mode == dbaasv1.PostgresClusterVersionUpgradeModePlatform {
				require.Equal(t, tt.in.scheduled.targetVersion, got.targetVersion)
				require.NotNil(t, got.scheduledAt)
			}
			if tt.wantState == dbaasv1.PostgresClusterUpgradeStateWaitingForWindow {
				require.Greater(t, got.requeueAfter, time.Duration(0))
			}
		})
	}
}

func TestPickScheduledUpgrade(t *testing.T) {
	t.Parallel()

	earlier := time.Date(2026, 12, 20, 2, 0, 0, 0, time.UTC)
	later := earlier.Add(7 * 24 * time.Hour)
	got := pickScheduledUpgrade([]dbaas.DbClusterScheduledMaintenance{
		{Type: dbaas.DbClusterScheduledMaintenanceTypeNodeMaintenance, Status: dbaas.DbClusterScheduledMaintenanceStatusScheduled, ScheduledAt: earlier},
		{Type: dbaas.DbClusterScheduledMaintenanceTypeUpgrade, Status: dbaas.DbClusterScheduledMaintenanceStatusScheduled, ScheduledAt: later, TargetVersion: &dbaas.DbClusterEngineVersion{EngineVersion: "16.12"}},
		{Type: dbaas.DbClusterScheduledMaintenanceTypeUpgrade, Status: dbaas.DbClusterScheduledMaintenanceStatusCompleted, ScheduledAt: earlier, TargetVersion: &dbaas.DbClusterEngineVersion{EngineVersion: "16.11"}},
		{Type: dbaas.DbClusterScheduledMaintenanceTypeUpgrade, Status: dbaas.DbClusterScheduledMaintenanceStatusScheduled, ScheduledAt: earlier, TargetVersion: &dbaas.DbClusterEngineVersion{EngineVersion: "16.11"}},
	})
	require.NotNil(t, got)
	require.Equal(t, "16.11", got.targetVersion)
	require.False(t, got.inProgress)

	inProgress := pickScheduledUpgrade([]dbaas.DbClusterScheduledMaintenance{
		{Type: dbaas.DbClusterScheduledMaintenanceTypeUpgrade, Status: dbaas.DbClusterScheduledMaintenanceStatusScheduled, ScheduledAt: earlier, TargetVersion: &dbaas.DbClusterEngineVersion{EngineVersion: "16.11"}},
		{Type: dbaas.DbClusterScheduledMaintenanceTypeUpgrade, Status: dbaas.DbClusterScheduledMaintenanceStatusInProgress, ScheduledAt: later, TargetVersion: &dbaas.DbClusterEngineVersion{EngineVersion: "16.12"}},
	})
	require.NotNil(t, inProgress)
	require.True(t, inProgress.inProgress)
	require.Equal(t, "16.12", inProgress.targetVersion)
	require.Nil(t, pickScheduledUpgrade(nil))
}

func TestValidateVersionUpgrade(t *testing.T) {
	t.Parallel()

	day := int32(0)
	hour := int32(2)
	require.NoError(t, validateVersionUpgrade(&dbaasv1.PostgresCluster{}))
	require.Error(t, validateVersionUpgrade(&dbaasv1.PostgresCluster{Spec: dbaasv1.PostgresClusterSpec{VersionUpgrade: &dbaasv1.PostgresClusterVersionUpgradeSpec{
		Policy: dbaasv1.PostgresClusterVersionUpgradePolicyLatestPatch,
	}}}))
	require.Error(t, validateVersionUpgrade(&dbaasv1.PostgresCluster{Spec: dbaasv1.PostgresClusterSpec{VersionUpgrade: &dbaasv1.PostgresClusterVersionUpgradeSpec{
		Mode: dbaasv1.PostgresClusterVersionUpgradeModePlatform,
	}}}))
	require.NoError(t, validateVersionUpgrade(&dbaasv1.PostgresCluster{Spec: dbaasv1.PostgresClusterSpec{
		MaintenanceDay: &day, MaintenanceStartAt: &hour,
		VersionUpgrade: &dbaasv1.PostgresClusterVersionUpgradeSpec{
			Mode:   dbaasv1.PostgresClusterVersionUpgradeModePlatform,
			Policy: dbaasv1.PostgresClusterVersionUpgradePolicyLatestPatch,
		},
	}}))
	require.NoError(t, validateVersionUpgrade(&dbaasv1.PostgresCluster{Spec: dbaasv1.PostgresClusterSpec{
		MaintenanceDay: &day, MaintenanceStartAt: &hour,
		VersionUpgrade: &dbaasv1.PostgresClusterVersionUpgradeSpec{Mode: dbaasv1.PostgresClusterVersionUpgradeModeOperator},
	}}))
	require.Error(t, validateVersionUpgrade(&dbaasv1.PostgresCluster{Spec: dbaasv1.PostgresClusterSpec{
		VersionUpgrade: &dbaasv1.PostgresClusterVersionUpgradeSpec{Mode: dbaasv1.PostgresClusterVersionUpgradeModeOperator},
	}}))
}

func TestSpecToUpdateRequestVersionUpgrade(t *testing.T) {
	t.Parallel()

	h := &Handler{}
	day := int32(0)
	hour := int32(2)
	pg := &dbaasv1.PostgresCluster{}
	pg.Name = "pg"
	pg.Spec.MaintenanceDay = &day
	pg.Spec.MaintenanceStartAt = &hour
	pg.Spec.VersionUpgrade = &dbaasv1.PostgresClusterVersionUpgradeSpec{
		Mode:   dbaasv1.PostgresClusterVersionUpgradeModePlatform,
		Policy: dbaasv1.PostgresClusterVersionUpgradePolicyLatestMinor,
	}

	req := h.specToUpdateRequest(pg, nil, "", "17.2")
	require.NotNil(t, req.AutoUpgradePolicy)
	require.Equal(t, dbaas.DbClusterAutoUpgradePolicyLatestMinor, *req.AutoUpgradePolicy)
	require.NotNil(t, req.EngineVersion)
	require.Equal(t, "17.2", *req.EngineVersion)
	require.NotNil(t, req.MaintenanceDay)
	require.Equal(t, uint(0), *req.MaintenanceDay)

	pg.Spec.VersionUpgrade = nil
	req = h.specToUpdateRequest(pg, nil, "", "")
	require.NotNil(t, req.AutoUpgradePolicy)
	require.Equal(t, dbaas.DbClusterAutoUpgradePolicyNone, *req.AutoUpgradePolicy)
	require.Nil(t, req.EngineVersion)
}

func TestRequiresUpdateMaintenanceAndPolicy(t *testing.T) {
	t.Parallel()

	h := &Handler{}
	day := int32(0)
	hour := int32(2)
	fetchedDay := uint(0)
	fetchedHour := uint(3)
	pg := &dbaasv1.PostgresCluster{}
	pg.Name = "pg"
	pg.Spec.Instances = 1
	pg.Spec.StorageGB = 20
	pg.Spec.MaintenanceDay = &day
	pg.Spec.MaintenanceStartAt = &hour
	fetched := &dbaas.DbCluster{
		Name: "pg", Replicas: 1, AllocatedStorage: 20,
		MaintenanceDay: &fetchedDay, MaintenanceStartAt: &fetchedHour,
	}
	require.True(t, h.requiresUpdate(pg, fetched, nil, ""))

	fetched.MaintenanceStartAt = uintPtr(2)
	require.False(t, h.requiresUpdate(pg, fetched, nil, ""))

	fetched.AutoUpgradePolicy = dbaas.DbClusterAutoUpgradePolicyLatestVersion
	require.True(t, h.requiresUpdate(pg, fetched, nil, ""))
}

func uintPtr(v uint) *uint {
	return &v
}
