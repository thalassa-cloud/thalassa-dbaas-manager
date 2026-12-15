package postgrescluster

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/thalassa-cloud/client-go/dbaas"

	dbaasv1 "github.com/thalassa-cloud/thalassa-dbaas-manager/api/v1"
	stdconditions "github.com/thalassa-cloud/thalassa-dbaas-manager/internal/conditions"
	"github.com/thalassa-cloud/thalassa-dbaas-manager/internal/engineversion"
)

const upgradeReconcileCap = 5 * time.Minute

var errVersionDowngrade = errors.New("postgres version downgrade is not supported")

func effectiveUpgradeMode(pg *dbaasv1.PostgresCluster) dbaasv1.PostgresClusterVersionUpgradeMode {
	if pg == nil || pg.Spec.VersionUpgrade == nil || pg.Spec.VersionUpgrade.Mode == "" {
		return dbaasv1.PostgresClusterVersionUpgradeModeNone
	}
	return pg.Spec.VersionUpgrade.Mode
}

func specUpgradePolicy(pg *dbaasv1.PostgresCluster) string {
	if pg == nil || pg.Spec.VersionUpgrade == nil {
		return ""
	}
	return string(pg.Spec.VersionUpgrade.Policy)
}

// autoUpgradePolicyForSpec is the policy written to Thalassa.
// None and Operator send none. Platform sends the spec policy.
func autoUpgradePolicyForSpec(pg *dbaasv1.PostgresCluster) string {
	if effectiveUpgradeMode(pg) == dbaasv1.PostgresClusterVersionUpgradeModePlatform {
		return specUpgradePolicy(pg)
	}
	return string(dbaas.DbClusterAutoUpgradePolicyNone)
}

func autoUpgradePolicyPointer(pg *dbaasv1.PostgresCluster) *dbaas.DbClusterAutoUpgradePolicy {
	policy := autoUpgradePolicyForSpec(pg)
	if policy == "" {
		return nil
	}
	parsed := dbaas.DbClusterAutoUpgradePolicy(policy)
	return &parsed
}

func upgradePolicyDrift(pg *dbaasv1.PostgresCluster, fetchedPolicy dbaas.DbClusterAutoUpgradePolicy) bool {
	desired := autoUpgradePolicyForSpec(pg)
	fetched := string(fetchedPolicy)
	if desired == string(dbaas.DbClusterAutoUpgradePolicyNone) {
		return fetched != "" && fetched != desired
	}
	return fetched != desired
}

func maintenanceFieldDrift(desired *int32, fetched *uint) bool {
	if desired == nil {
		return false
	}
	if fetched == nil {
		return true
	}
	return uint(*desired) != *fetched
}

func validateVersionUpgrade(pg *dbaasv1.PostgresCluster) error {
	if pg == nil {
		return errors.New("postgres cluster is required")
	}
	switch effectiveUpgradeMode(pg) {
	case dbaasv1.PostgresClusterVersionUpgradeModeNone:
		if specUpgradePolicy(pg) != "" {
			return errors.New("policy can only be set when version upgrade mode is Platform")
		}
	case dbaasv1.PostgresClusterVersionUpgradeModePlatform:
		if specUpgradePolicy(pg) == "" {
			return errors.New("platform upgrade requires a policy")
		}
		if pg.Spec.MaintenanceDay == nil || pg.Spec.MaintenanceStartAt == nil {
			return errors.New("platform upgrade requires maintenanceDay and maintenanceStartAt")
		}
	case dbaasv1.PostgresClusterVersionUpgradeModeOperator:
		if specUpgradePolicy(pg) != "" {
			return errors.New("policy can only be set when version upgrade mode is Platform")
		}
		if pg.Spec.MaintenanceDay == nil || pg.Spec.MaintenanceStartAt == nil {
			return errors.New("operator upgrade requires maintenanceDay and maintenanceStartAt")
		}
	default:
		return fmt.Errorf("unsupported version upgrade mode %q", effectiveUpgradeMode(pg))
	}
	if pg.Spec.MaintenanceDay != nil && (*pg.Spec.MaintenanceDay < 0 || *pg.Spec.MaintenanceDay > 6) {
		return errors.New("maintenanceDay must be from 0 to 6")
	}
	if pg.Spec.MaintenanceStartAt != nil && (*pg.Spec.MaintenanceStartAt < 0 || *pg.Spec.MaintenanceStartAt > 23) {
		return errors.New("maintenanceStartAt must be from 0 to 23")
	}
	return nil
}

func inMaintenanceWindow(now time.Time, day, hour int32) bool {
	if day < 0 || day > 6 || hour < 0 || hour > 23 {
		return false
	}
	now = now.UTC()
	return int32(now.Weekday()) == day && int32(now.Hour()) == hour
}

func nextMaintenanceWindowStart(now time.Time, day, hour int32) time.Time {
	now = now.UTC()
	deltaDays := (int(day) - int(now.Weekday()) + 7) % 7
	start := time.Date(now.Year(), now.Month(), now.Day(), int(hour), 0, 0, 0, time.UTC).AddDate(0, 0, deltaDays)
	if !start.After(now) {
		start = start.AddDate(0, 0, 7)
	}
	return start
}

func maintenanceWait(now time.Time, day, hour int32) time.Duration {
	until := nextMaintenanceWindowStart(now, day, hour).Sub(now)
	if until < time.Second {
		return time.Second
	}
	if until > upgradeReconcileCap {
		return upgradeReconcileCap
	}
	return until
}

type scheduledUpgrade struct {
	targetVersion string
	scheduledAt   time.Time
	inProgress    bool
}

type upgradeDecision struct {
	applyEngineVersion bool
	engineVersion      string
	state              dbaasv1.PostgresClusterUpgradeState
	targetVersion      string
	scheduledAt        *metav1.Time
	requeueAfter       time.Duration
	downgrade          bool
	downgradeMessage   string
	recordApplied      bool
}

type upgradeInput struct {
	now              time.Time
	mode             dbaasv1.PostgresClusterVersionUpgradeMode
	specVersion      string
	appliedVersion   string
	resolvedVersion  string
	runningVersion   string
	clusterStatus    string
	maintenanceDay   *int32
	maintenanceStart *int32
	scheduled        *scheduledUpgrade
}

func decideUpgrade(in upgradeInput) upgradeDecision {
	if in.mode == "" {
		in.mode = dbaasv1.PostgresClusterVersionUpgradeModeNone
	}
	switch in.mode {
	case dbaasv1.PostgresClusterVersionUpgradeModePlatform:
		return decidePlatformUpgrade(in)
	case dbaasv1.PostgresClusterVersionUpgradeModeOperator:
		return decideOperatorUpgrade(in)
	default:
		return decideNoneUpgrade(in)
	}
}

func decideNoneUpgrade(in upgradeInput) upgradeDecision {
	decision := upgradeDecision{state: dbaasv1.PostgresClusterUpgradeStateIdle}
	if in.appliedVersion == "" || in.specVersion == in.appliedVersion {
		decision.recordApplied = in.appliedVersion == ""
		return decision
	}
	return decideExplicitVersionChange(in, decision)
}

func decideExplicitVersionChange(in upgradeInput, decision upgradeDecision) upgradeDecision {
	if in.runningVersion != "" && in.resolvedVersion != "" && engineversion.CompareVersionStrings(in.resolvedVersion, in.runningVersion) < 0 {
		decision.downgrade = true
		decision.downgradeMessage = fmt.Sprintf("resolved PostgreSQL version %s is older than running version %s", in.resolvedVersion, in.runningVersion)
		decision.targetVersion = in.resolvedVersion
		return decision
	}
	if in.runningVersion == "" || in.resolvedVersion == "" || engineversion.CompareVersionStrings(in.resolvedVersion, in.runningVersion) == 0 {
		decision.recordApplied = true
		return decision
	}
	if versionChangeBlocked(in.clusterStatus) {
		decision.targetVersion = in.resolvedVersion
		decision.requeueAfter = 30 * time.Second
		if clusterUpgradeInProgress(in.clusterStatus) {
			decision.state = dbaasv1.PostgresClusterUpgradeStateInProgress
		}
		return decision
	}
	decision.applyEngineVersion = true
	decision.engineVersion = in.resolvedVersion
	decision.recordApplied = true
	decision.state = dbaasv1.PostgresClusterUpgradeStateInProgress
	decision.targetVersion = in.resolvedVersion
	return decision
}

func decideOperatorUpgrade(in upgradeInput) upgradeDecision {
	decision := upgradeDecision{state: dbaasv1.PostgresClusterUpgradeStateIdle}
	if in.runningVersion != "" && in.resolvedVersion != "" && engineversion.CompareVersionStrings(in.resolvedVersion, in.runningVersion) < 0 {
		decision.downgrade = true
		decision.downgradeMessage = fmt.Sprintf("resolved PostgreSQL version %s is older than running version %s", in.resolvedVersion, in.runningVersion)
		decision.targetVersion = in.resolvedVersion
		return decision
	}
	newer := in.resolvedVersion != "" && in.runningVersion != "" && engineversion.CompareVersionStrings(in.resolvedVersion, in.runningVersion) > 0
	if !newer {
		if clusterUpgradeInProgress(in.clusterStatus) {
			decision.state = dbaasv1.PostgresClusterUpgradeStateInProgress
			decision.targetVersion = in.resolvedVersion
			decision.requeueAfter = 30 * time.Second
		}
		return decision
	}
	decision.targetVersion = in.resolvedVersion
	if clusterUpgradeInProgress(in.clusterStatus) {
		decision.state = dbaasv1.PostgresClusterUpgradeStateInProgress
		decision.requeueAfter = 30 * time.Second
		return decision
	}
	if !clusterReady(in.clusterStatus) {
		decision.state = dbaasv1.PostgresClusterUpgradeStateWaitingForWindow
		decision.requeueAfter = 30 * time.Second
		return decision
	}
	if in.maintenanceDay == nil || in.maintenanceStart == nil || !inMaintenanceWindow(in.now, *in.maintenanceDay, *in.maintenanceStart) {
		decision.state = dbaasv1.PostgresClusterUpgradeStateWaitingForWindow
		if in.maintenanceDay != nil && in.maintenanceStart != nil {
			decision.requeueAfter = maintenanceWait(in.now, *in.maintenanceDay, *in.maintenanceStart)
		} else {
			decision.requeueAfter = 30 * time.Second
		}
		return decision
	}
	decision.applyEngineVersion = true
	decision.engineVersion = in.resolvedVersion
	decision.recordApplied = true
	decision.state = dbaasv1.PostgresClusterUpgradeStateInProgress
	return decision
}

func decidePlatformUpgrade(in upgradeInput) upgradeDecision {
	decision := upgradeDecision{state: dbaasv1.PostgresClusterUpgradeStateIdle}
	if in.scheduled != nil {
		decision.targetVersion = in.scheduled.targetVersion
		if !in.scheduled.scheduledAt.IsZero() {
			scheduledAt := metav1.NewTime(in.scheduled.scheduledAt)
			decision.scheduledAt = &scheduledAt
		}
		if in.scheduled.inProgress {
			decision.state = dbaasv1.PostgresClusterUpgradeStateInProgress
		} else {
			decision.state = dbaasv1.PostgresClusterUpgradeStateScheduled
		}
	}
	if clusterUpgradeInProgress(in.clusterStatus) {
		decision.state = dbaasv1.PostgresClusterUpgradeStateInProgress
		if decision.targetVersion == "" {
			decision.targetVersion = in.resolvedVersion
		}
	}
	return decision
}

func clusterReady(status string) bool {
	return strings.EqualFold(status, stdconditions.ResourceStatusReady)
}

func clusterUpgradeInProgress(status string) bool {
	switch strings.ToLower(status) {
	case string(dbaas.DbClusterStatusUpdating),
		string(dbaas.DbClusterStatusUpgradingMajorVersion),
		string(dbaas.DbClusterStatusUpgradingMinorVersion):
		return true
	default:
		return false
	}
}

func versionChangeBlocked(status string) bool {
	switch strings.ToLower(status) {
	case string(dbaas.DbClusterStatusPending),
		string(dbaas.DbClusterStatusCreating),
		string(dbaas.DbClusterStatusUpdating),
		string(dbaas.DbClusterStatusUpgradingMajorVersion),
		string(dbaas.DbClusterStatusUpgradingMinorVersion):
		return true
	default:
		return false
	}
}

func pickScheduledUpgrade(list []dbaas.DbClusterScheduledMaintenance) *scheduledUpgrade {
	var scheduled *dbaas.DbClusterScheduledMaintenance
	for i := range list {
		item := &list[i]
		if item.Type != dbaas.DbClusterScheduledMaintenanceTypeUpgrade {
			continue
		}
		switch item.Status {
		case dbaas.DbClusterScheduledMaintenanceStatusInProgress:
			return maintenanceToScheduled(item, true)
		case dbaas.DbClusterScheduledMaintenanceStatusScheduled:
			if scheduled == nil || item.ScheduledAt.Before(scheduled.ScheduledAt) {
				scheduled = item
			}
		}
	}
	if scheduled == nil {
		return nil
	}
	return maintenanceToScheduled(scheduled, false)
}

func maintenanceToScheduled(item *dbaas.DbClusterScheduledMaintenance, inProgress bool) *scheduledUpgrade {
	if item == nil {
		return nil
	}
	out := &scheduledUpgrade{
		scheduledAt: item.ScheduledAt,
		inProgress:  inProgress,
	}
	if item.TargetVersion != nil {
		out.targetVersion = item.TargetVersion.EngineVersion
	}
	return out
}

func (h *Handler) planVersionUpgrade(ctx context.Context, pg *dbaasv1.PostgresCluster, fetched *dbaas.DbCluster, resolved string, now time.Time) (upgradeDecision, error) {
	var scheduled *scheduledUpgrade
	if effectiveUpgradeMode(pg) == dbaasv1.PostgresClusterVersionUpgradeModePlatform {
		if h == nil || h.DbaasClient == nil {
			return upgradeDecision{}, errors.New("dbaas client is required")
		}
		if pg.Status.ResourceID == "" {
			return upgradeDecision{}, errors.New("cluster identity is required")
		}
		list, err := h.DbaasClient.ListScheduledMaintenances(ctx, pg.Status.ResourceID)
		if err != nil {
			return upgradeDecision{}, fmt.Errorf("list scheduled maintenances: %w", err)
		}
		scheduled = pickScheduledUpgrade(list)
	}
	running := ""
	status := ""
	if fetched != nil {
		running = fetched.EngineVersion
		status = string(fetched.Status)
	}
	applied := ""
	specVersion := ""
	var day, start *int32
	if pg != nil {
		applied = pg.Status.AppliedPostgresVersion
		specVersion = pg.Spec.PostgresVersion
		day = pg.Spec.MaintenanceDay
		start = pg.Spec.MaintenanceStartAt
	}
	return decideUpgrade(upgradeInput{
		now:              now,
		mode:             effectiveUpgradeMode(pg),
		specVersion:      specVersion,
		appliedVersion:   applied,
		resolvedVersion:  resolved,
		runningVersion:   running,
		clusterStatus:    status,
		maintenanceDay:   day,
		maintenanceStart: start,
		scheduled:        scheduled,
	}), nil
}

func applyUpgradeStatus(pg *dbaasv1.PostgresCluster, decision upgradeDecision) {
	if pg == nil {
		return
	}
	state := decision.state
	if state == "" {
		state = dbaasv1.PostgresClusterUpgradeStateIdle
	}
	pg.Status.Upgrade = &dbaasv1.PostgresClusterUpgradeStatus{
		TargetVersion: decision.targetVersion,
		ScheduledAt:   decision.scheduledAt,
		State:         state,
	}
}
