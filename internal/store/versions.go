package store

// AppVersion is one version an app has run: what it was, when it last ran,
// and how it got there. The Updates tab lists these as rollback targets, so
// every field has to be something fog watched happen — a digest it deployed,
// a commit it built — never something inferred from a tag that has since
// moved.
type AppVersion struct {
	ID     int64  `json:"id"`
	AppID  int64  `json:"appId"`
	Source string `json:"source"` // image | git
	Ref    string `json:"ref"`    // sha256:… digest, or commit sha
	Image  string `json:"image,omitempty"`
	Rev    int64  `json:"rev"`
	Actor  string `json:"actor,omitempty"`
	// CreatedAt is when this version last went live; FirstAt when it first
	// did. They differ once a version has been deployed more than once —
	// after a rollback, or a redeploy of the same image.
	CreatedAt string `json:"createdAt"`
	FirstAt   string `json:"firstAt,omitempty"`
	// Deploys counts how many times this exact ref has gone live.
	Deploys int `json:"deploys,omitempty"`
	// DeployID is the deploy that last put this version live — whose log
	// is this version's deploy output. 0 for versions recorded before fog
	// linked them, or whose deploy has since been pruned.
	DeployID int64 `json:"deployId,omitempty"`
	// HasLog says that deploy still carries its log (ListAppVersions only).
	HasLog bool `json:"hasLog,omitempty"`
}

// RecordAppVersion appends the version a deploy just landed on. An empty ref
// records nothing: a version fog cannot name is not a version it can offer
// to go back to, and a blank row would sit in the list as an untakeable
// rollback target.
//
// deployID is the deploy that landed it (0 for none), so the version's
// deploy output can be found from the version.
func (s *Store) RecordAppVersion(appID int64, source, ref, image string, rev int64, actor string, deployID int64) error {
	if ref == "" {
		return nil
	}
	_, err := s.db.Exec(`INSERT INTO app_versions (app_id, source, ref, image, rev, actor, created_at, deploy_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, appID, source, ref, image, rev, actor, now(), nullID(deployID))
	return err
}

// nullID stores 0 as NULL: deploy_id is a foreign key, and 0 names no row.
func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

const versionCols = `id, app_id, source, ref, image, rev, actor, created_at, COALESCE(deploy_id, 0)`
const versionColsV = `v.id, v.app_id, v.source, v.ref, v.image, v.rev, v.actor, v.created_at, COALESCE(v.deploy_id, 0)`

func scanVersion(sc scanner) (AppVersion, error) {
	var v AppVersion
	err := sc.Scan(versionDest(&v)...)
	return v, err
}

func versionDest(v *AppVersion) []any {
	return []any{&v.ID, &v.AppID, &v.Source, &v.Ref, &v.Image, &v.Rev, &v.Actor, &v.CreatedAt, &v.DeployID}
}

// CurrentAppVersion is the version the app most recently deployed — what is
// running now, as far as fog saw. ErrNotFound before the first deploy this
// table witnessed (apps that last deployed before it existed have no rows).
func (s *Store) CurrentAppVersion(appID int64) (*AppVersion, error) {
	return ptr(queryOne(s.db, scanVersion, `SELECT `+versionCols+` FROM app_versions WHERE app_id = ? ORDER BY id DESC LIMIT 1`, appID))
}

// ListAppVersions returns the app's distinct versions, most recently run
// first. Distinct on purpose: three redeploys of one image are one place to
// go back to, and a list that repeated them would push the version an
// operator actually wants off the end of it.
func (s *Store) ListAppVersions(appID int64, limit int) ([]AppVersion, error) {
	return queryAll(s.db, func(sc scanner) (AppVersion, error) {
		var v AppVersion
		err := sc.Scan(append(versionDest(&v), &v.FirstAt, &v.Deploys, &v.HasLog)...)
		return v, err
	}, `SELECT `+versionColsV+`, g.first_at, g.deploys, COALESCE(d.log != '', 0)
		FROM app_versions v
		JOIN (SELECT ref, MAX(id) AS last_id, MIN(created_at) AS first_at, COUNT(*) AS deploys
		      FROM app_versions WHERE app_id = ? GROUP BY ref) g ON g.last_id = v.id
		LEFT JOIN deploys d ON d.id = v.deploy_id
		ORDER BY v.id DESC LIMIT ?`, appID, limit)
}

// AppVersionByRef finds one recorded version of an app by its ref — the
// rollback target lookup, and the check that a requested ref is one this app
// has actually run rather than an arbitrary digest handed to the API.
func (s *Store) AppVersionByRef(appID int64, ref string) (*AppVersion, error) {
	return ptr(queryOne(s.db, scanVersion, `SELECT `+versionCols+` FROM app_versions
		WHERE app_id = ? AND ref = ? ORDER BY id DESC LIMIT 1`, appID, ref))
}

// PruneAppVersions trims each app's version history to its newest keep
// rows. Nothing references a version row — a rollback finds its target by
// ref among the rows that are left — and the newest row, what the app runs
// now, always survives. The reference runs the other way: a version row
// holds back the revision it ran under (PruneRevisions), so trimming here
// first is what lets those revisions go too. Returns rows deleted.
func (s *Store) PruneAppVersions(keep int) (int64, error) {
	r, err := s.db.Exec(`DELETE FROM app_versions WHERE id IN (
		SELECT id FROM (SELECT id, ROW_NUMBER() OVER (PARTITION BY app_id ORDER BY id DESC) AS n FROM app_versions)
		WHERE n > ?)`, max(keep, 1))
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// versionDeploysSQL selects the deploys behind each app's newest n distinct
// versions — the deploys whose output the Updates tab offers beside them.
// Deploy retention spares these, so a version still listed keeps its log
// however many deploys have run since. Takes n as its one parameter.
const versionDeploysSQL = `SELECT v.deploy_id FROM app_versions v JOIN (
		SELECT id, ROW_NUMBER() OVER (PARTITION BY app_id ORDER BY id DESC) AS n
		FROM (SELECT MAX(id) AS id, app_id FROM app_versions GROUP BY app_id, ref)
	) g ON g.id = v.id WHERE g.n <= ? AND v.deploy_id IS NOT NULL`
