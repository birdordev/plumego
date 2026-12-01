package cloudtest

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func seedLaunchRollout(t *testing.T, db *sql.DB, target rolloutPowerTarget) *publicCloudCreationFixture {
	t.Helper()
	seedPowerDrillData(t, db, target.fixture(), target.parked)
	seedRolloutAuditReader(t, db)
	seedRolloutManagementReviewer(t, db)
	spec := provider.InstanceSpec{Name: "Private service", Size: "S5.MEDIUM2", ImageID: "img-fixture", NetworkID: "subnet-fixture", SecurityGroup: "sg-fixture"}
	vpc := "vpc-fixture"
	switch target.provider {
	case provider.AlibabaECS:
		spec.Size, spec.NetworkID = "ecs.g7.large", "vsw-fixture"
	case provider.HuaweiECS:
		spec = provider.InstanceSpec{Name: "private-service", Size: "s3.large.1", ImageID: fixtureHuaweiImage, NetworkID: fixtureHuaweiNetwork, SecurityGroup: fixtureHuaweiGroup}
		vpc = fixtureHuaweiVPC
	}
	fixture := &publicCloudCreationFixture{provider: target.provider, region: target.region, account: target.account, instance: target.instance, spec: spec}
	pitrExec(t, db, `INSERT INTO cmp_instance_approval_rules VALUES ('tenant','project','create')`)
	pitrExec(t, db, `INSERT INTO cmp_instance_offerings VALUES ('tenant',$1,$2,$3)`, target.provider, target.region, spec.Size)
	pitrExec(t, db, `INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		SELECT 'tenant',$1,$2,kind,1,now() FROM (VALUES ('image'),('subnet'),('security-group')) AS v(kind)`, target.provider, target.region)
	pitrExec(t, db, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,links)
		SELECT s.scope_id,d.asset,d.asset,'available',1,d.links FROM cmp_inventory_scopes AS s JOIN (VALUES
		('image',$3::text,'[]'::jsonb),('subnet',$4,jsonb_build_array(jsonb_build_object('kind','network','id',$6::text,'relation','in_network'))),
		('security-group',$5,$7::jsonb)) AS d(kind,asset,links) USING (kind) WHERE (s.account_id,s.region)=($1,$2)`,
		target.provider, target.region, spec.ImageID, spec.NetworkID, spec.SecurityGroup, vpc, fixture.groupLinks())
	return fixture
}

func verifyLaunchWorkerRollback(t *testing.T, db *sql.DB, baseline, candidate, dsn string, target rolloutPowerTarget, fixture *publicCloudCreationFixture, id string) {
	t.Helper()
	// 序列记录旧 Worker 到达派发登记，触发器拒绝事务时仍保留观测。
	pitrExec(t, db, `CREATE SEQUENCE fixture_launch_arm;
		CREATE FUNCTION fixture_mark_launch_arm() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN PERFORM nextval('fixture_launch_arm'); RETURN NEW; END $$;
		CREATE TRIGGER a_fixture_mark_launch_arm BEFORE UPDATE OF status ON cmp_instance_operations FOR EACH ROW
		WHEN (OLD.status='queued' AND NEW.status='applying' AND NEW.action='create') EXECUTE FUNCTION fixture_mark_launch_arm();`)
	fixture.persistedToken = func(ctx context.Context) (string, error) {
		var token string
		err := db.QueryRowContext(ctx, "SELECT launch_token FROM cmp_instance_launches WHERE operation_id=$1", id).Scan(&token)
		return token, err
	}
	hosts := slices.Clone(target.hosts)
	switch target.provider {
	case provider.TencentCVM:
		hosts = append(hosts, "vpc.tencentcloudapi.com")
	case provider.HuaweiECS:
		hosts = append(hosts, "vpc."+target.region+".myhuaweicloud.com")
	}
	workers := rolloutWorkerProcessStarter(t, dsn, launchRolloutProfile(t, target, fixture.spec.Size), "long", hosts,
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
	const worker = "fixture-legacy-launch-worker"
	stop := workers(baseline, "dispatch", worker)
	pitrWait(t, "legacy Worker to attempt dispatch and continue polling", func(ctx context.Context) (bool, error) {
		var observed bool
		err := db.QueryRowContext(ctx, `SELECT (SELECT is_called FROM fixture_launch_arm) AND EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE application_name=$1 AND state='idle' AND lower(query)='commit')`, worker).Scan(&observed)
		return observed, err
	})
	stop(false)
	var state, task string
	var attempts int
	if err := db.QueryRowContext(t.Context(), `SELECT op.status,t.status,t.attempts FROM cmp_instance_operations AS op
		JOIN cmp_operation_tasks AS t ON t.id=op.operation_id WHERE op.operation_id=$1`, id).Scan(&state, &task, &attempts); err != nil || state != "queued" || task != "leased" || attempts != 1 || fixture.writes.Load() != 0 {
		t.Fatalf("legacy launch escaped the database guard: operation=%s task=%s attempts=%d writes=%d error=%v", state, task, attempts, fixture.writes.Load(), err)
	}
	pitrExec(t, db, "UPDATE cmp_operation_tasks SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1", id)
	stop = workers(candidate, "dispatch", "fixture-current-launch-worker")
	waitPITRDone(t, db, id)
	stop(false)
	var settled bool
	if err := db.QueryRowContext(t.Context(), `SELECT o.status='failed' AND o.outcome_reason='dispatch_unavailable' AND l.released_at IS NOT NULL
		AND NOT EXISTS (SELECT FROM cmp_instance_operation_events WHERE operation_id=$1 AND status='applying')
		FROM cmp_instance_operations AS o JOIN cmp_instance_launches AS l USING(operation_id) WHERE o.operation_id=$1`, id).Scan(&settled); err != nil || !settled || fixture.writes.Load() != 0 {
		t.Fatalf("candidate did not settle the guarded launch: %t %v; writes=%d", settled, err, fixture.writes.Load())
	}
	t.Log("legacy Worker attempted the database transition and continued polling; candidate settled without a provider write")
}

func launchRolloutProfile(t *testing.T, target rolloutPowerTarget, size string) string {
	t.Helper()
	profile := cloud.PublicCloudProfile{Ref: "fixture/pitr", Config: publiccloud.Config{
		Regions: []string{target.region}, AccountID: target.account, InstanceCreateSizes: []string{size},
	}}
	if target.provider == provider.HuaweiECS {
		profile.ProjectID, profile.IAMToken, profile.HuaweiRootVolumeType = fixtureHuaweiProject, fixtureHuaweiIAM, "SSD"
	} else {
		profile.AccessKeyID, profile.AccessKeySecret, profile.SecurityToken = fixtureLaunchKey, fixtureLaunchSecret, fixtureLaunchSession
	}
	path := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(path, launchRolloutJSON(t, profile), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
