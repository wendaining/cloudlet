package workboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/siteartifact"
	"github.com/wendaining/cloudlet/migrations"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const siteVerifier = "cloudlet/site-index/v1"
const maxCheckBytes = 2 << 20

type Check struct {
	RunID             *uuid.UUID
	ID                uuid.UUID
	ProjectID         uuid.UUID
	TaskID            uuid.UUID
	ActorID           uuid.UUID
	SiteID            uuid.UUID
	SiteName          string
	VersionID         uuid.UUID
	ArtifactDigest    string
	Host              string
	Revision          time.Time
	Instance          string
	SchemaVersion     int64
	Verifier          string
	RequirementDigest string
	ExpectedText      string
	StatusCode        int
	ResponseDigest    string
	Passed            bool
	CheckedAt         time.Time
	Changes           []string `gorm:"-"`
}

func (Check) TableName() string { return "work_checks" }

type CheckInput struct {
	RunID           *uuid.UUID
	LeaseToken      string
	ExpectedVersion int
	SiteName        string
	ExpectedText    string
}

// Manual checks and checklist edits may continue until a worker actually
// claims the task. Writers hold the task lock during the final check.
func ensureRunInputsEditable(db *gorm.DB, taskID uuid.UUID) error {
	var active bool
	if err := db.Raw("SELECT EXISTS(SELECT 1 FROM work_runs WHERE task_id=? AND state='running')", taskID).Row().Scan(&active); err != nil {
		return fmt.Errorf("查询任务 %s 的执行状态: %w", taskID, err)
	}
	if active {
		return conflict("执行期间不能修改前置任务、检查项或验收条件，请先取消当前执行")
	}
	return nil
}

// Check the lease before contacting the Gateway, then take the same lock
// order as Report (run first, task second) before storing the observation.
func (in CheckInput) authorize(db *gorm.DB, projectID, taskID, actorID uuid.UUID, lock bool) error {
	if in.RunID == nil {
		return ensureRunInputsEditable(db, taskID)
	}
	var run Run
	query := db.Where("id=? AND project_id=? AND task_id=?", *in.RunID, projectID, taskID)
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := query.Take(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("核对执行 %s 的验收权限: %w", *in.RunID, err)
	}
	if err := run.authenticate(actorID, in.LeaseToken); err != nil {
		return err
	}
	now, err := databaseTime(db)
	if err != nil {
		return err
	}
	if err := run.active(now); err != nil {
		return err
	}
	var saved Check
	err = db.Select("site_name", "expected_text").Where("project_id=? AND task_id=?", projectID, taskID).Order("checked_at DESC,id DESC").Take(&saved).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("核对任务 %s 已保存的验收条件: %w", taskID, err)
	}
	if saved.SiteName != in.SiteName || saved.ExpectedText != in.ExpectedText {
		return conflict("执行端不能替换已保存的验收条件")
	}
	return nil
}

type currentSite struct {
	SiteID         uuid.UUID
	VersionID      uuid.UUID
	ArtifactDigest string
	Host           string
	Revision       time.Time
}

func readCurrentSite(tx *gorm.DB, projectID uuid.UUID, name string, lock bool) (currentSite, error) {
	var site currentSite
	q := `SELECT sites.id AS site_id, versions.id AS version_id, versions.artifact_digest,
        routes.host, routes.updated_at AS revision
    FROM static_sites sites
    JOIN project_routes routes ON routes.project_id=sites.project_id AND routes.resource=sites.id::text AND routes.static_site_primary
    JOIN static_site_versions versions ON versions.id=routes.static_site_version_id AND versions.site_id=sites.id
    WHERE sites.project_id=? AND sites.name=?`
	if lock {
		q += " FOR SHARE OF routes"
	}
	stmt := tx.Raw(q, projectID, name).Scan(&site)
	if stmt.Error != nil {
		return currentSite{}, fmt.Errorf("查询站点 %s 的活动版本: %w", name, stmt.Error)
	}
	if stmt.RowsAffected == 0 {
		return currentSite{}, ErrNotFound
	}
	return site, nil
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func requirements(title, description string) string {
	return digest([]byte(title + "\x00" + description))
}
func (c Check) changes(site currentSite, instance, requirement string) []string {
	reasons := []string{}
	if site.SiteID == uuid.Nil {
		reasons = append(reasons, "站点已停止发布")
	} else {
		if site.SiteID != c.SiteID || site.VersionID != c.VersionID || site.ArtifactDigest != c.ArtifactDigest {
			reasons = append(reasons, "发布版本已变更")
		} else if site.Host != c.Host || !site.Revision.Equal(c.Revision) {
			reasons = append(reasons, "域名或发布配置已变更")
		}
	}
	if c.Instance != instance {
		reasons = append(reasons, "运行环境已变更")
	}
	if c.SchemaVersion != migrations.Version {
		reasons = append(reasons, "数据库结构已变更")
	}
	if c.Verifier != siteVerifier {
		reasons = append(reasons, "验收程序已变更")
	}
	if c.RequirementDigest != requirement {
		reasons = append(reasons, "任务要求已变更")
	}
	return reasons
}

// The destination is always the configured Gateway listener. The site owner
// controls only the Host from the published route, never the network address.
func observeIndex(ctx context.Context, address, host, expected string) (int, string, bool, error) {
	hostname, port, err := net.SplitHostPort(address)
	if err != nil {
		return 0, "", false, fmt.Errorf("读取 Gateway 地址: %w", err)
	}
	if ip, err := netip.ParseAddr(hostname); err == nil && ip.IsUnspecified() {
		hostname = "127.0.0.1"
		if ip.Is6() {
			hostname = "::1"
		}
	}
	if hostname == "" {
		hostname = "127.0.0.1"
	}
	target := url.URL{Scheme: "http", Host: net.JoinHostPort(hostname, port), Path: "/"}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return 0, "", false, fmt.Errorf("创建首页验收请求: %w", err)
	}
	req.Host = host
	client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", false, fmt.Errorf("请求站点 %s 首页: %w", host, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCheckBytes+1))
	if err != nil {
		return 0, "", false, fmt.Errorf("读取站点 %s 的验收响应: %w", host, err)
	}
	if len(data) > maxCheckBytes {
		return 0, "", false, invalid("验收页面超过 2 MiB")
	}
	return resp.StatusCode, digest(data), resp.StatusCode == 200 && bytes.Contains(data, []byte(expected)), nil
}

func (s *Store) CheckSite(ctx context.Context, publisher *routes.Publisher, address string, projectID, taskID, actorID uuid.UUID, in CheckInput) (Check, error) {
	name, err := normalizeText(in.SiteName, "站点名称", 1, 63)
	if err != nil {
		return Check{}, err
	}
	expected, err := normalizeText(in.ExpectedText, "预期正文", 1, 500)
	if err != nil {
		return Check{}, err
	}
	if in.ExpectedVersion < 1 {
		return Check{}, invalid("缺少有效任务版本")
	}
	if (in.RunID == nil) != (in.LeaseToken == "") || (in.RunID != nil && *in.RunID == uuid.Nil) {
		return Check{}, invalid("执行编号与执行凭据必须一起提供")
	}
	in.SiteName, in.ExpectedText = name, expected
	if publisher == nil || address == "" || s.instance == "" {
		return Check{}, errors.New("验收需要已配置的运行环境和站点 Gateway")
	}
	db := s.db.WithContext(ctx)
	task, err := s.loadTask(db, projectID, taskID, false)
	if err != nil {
		return Check{}, err
	}
	if task.Version != in.ExpectedVersion {
		return Check{}, conflict("请先读取最新任务版本")
	}
	if err := ordinaryTask(db, taskID); err != nil {
		return Check{}, err
	}
	if err := in.authorize(db, projectID, taskID, actorID, false); err != nil {
		return Check{}, err
	}
	site, err := readCurrentSite(db, projectID, name, false)
	if err != nil {
		return Check{}, err
	}
	if _, err := publisher.Sync(ctx); err != nil {
		return Check{}, fmt.Errorf("同步站点 %s 路由: %w", name, err)
	}
	status, hash, passed, err := observeIndex(ctx, address, site.Host, expected)
	if err != nil {
		return Check{}, err
	}
	result := Check{RunID: in.RunID, ID: uuid.New(), ProjectID: projectID, TaskID: taskID, ActorID: actorID, SiteID: site.SiteID, SiteName: name, VersionID: site.VersionID, ArtifactDigest: site.ArtifactDigest, Host: site.Host, Revision: site.Revision,
		Instance: s.instance, SchemaVersion: migrations.Version, Verifier: siteVerifier, RequirementDigest: requirements(task.Title, task.Description), ExpectedText: expected, StatusCode: status, ResponseDigest: hash, Passed: passed, Changes: []string{}}
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if in.RunID != nil {
			if err := in.authorize(tx, projectID, taskID, actorID, true); err != nil {
				return err
			}
		}
		current, err := s.loadTask(tx, projectID, taskID, true)
		if err != nil {
			return err
		}
		if current.Version != task.Version {
			return conflict("验收期间任务已变更")
		}
		if in.RunID == nil {
			if err := ensureRunInputsEditable(tx, taskID); err != nil {
				return err
			}
		}
		live, err := readCurrentSite(tx, projectID, name, true)
		if err != nil {
			return err
		}
		if len(result.changes(live, s.instance, result.RequirementDigest)) > 0 {
			return conflict("验收期间站点版本已变更")
		}
		now, err := databaseTime(tx)
		if err != nil {
			return err
		}
		result.CheckedAt = now
		if err := tx.Create(&result).Error; err != nil {
			return fmt.Errorf("记录任务 %s 验收: %w", taskID, err)
		}
		if err := tx.Model(&current).Updates(map[string]any{"version": current.Version + 1, "updated_at": now}).Error; err != nil {
			return fmt.Errorf("更新任务 %s 验收版本: %w", taskID, err)
		}
		summary := "首页验收通过"
		if !passed {
			summary = "首页验收未通过"
		}
		evidence := fmt.Sprintf("%s/  HTTP %d\n预期正文包含 %s\n版本 %s\nSHA-256 %s", site.Host, status, expected, site.VersionID, hash)
		return recordTaskEvent(tx, &current, actorID, "site_checked", summary, evidence, nil, nil, now)
	})
	if err != nil {
		return Check{}, err
	}
	return result, nil
}

// CheckPage uses the immutable version observed by the Gateway check. A later
// deployment must never change the page associated with a historical result.
func (s *Store) CheckPage(ctx context.Context, projectID, checkID uuid.UUID) ([]byte, error) {
	var check Check
	err := s.db.WithContext(ctx).Where("project_id = ? AND id = ?", projectID, checkID).Take(&check).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("读取验收记录 %s: %w", checkID, err)
	}
	if check.StatusCode != http.StatusOK {
		return nil, conflict("此次验收未取得站点首页")
	}
	if s.runtime.Sites == nil {
		return nil, conflict("此环境未配置站点存储")
	}
	f, hash, err := s.runtime.Sites.OpenArchive(ctx, projectID.String(), check.SiteName, check.VersionID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("读取验收版本 %s: %w", check.VersionID, err)
	}
	defer f.Close()
	if hash != check.ArtifactDigest {
		return nil, conflict("站点归档与验收记录不一致")
	}
	page, err := siteartifact.ReadHomepage(f, hash)
	if err != nil {
		return nil, fmt.Errorf("核对验收版本 %s 的首页: %w", check.VersionID, err)
	}
	if digest(page) != check.ResponseDigest {
		return nil, conflict("首页与验收时的 Gateway 响应不一致")
	}
	return page, nil
}

func (s *Store) latestCheck(tx *gorm.DB, task Task, lock bool) (*Check, error) {
	var c Check
	err := tx.Where("project_id = ? AND task_id = ?", task.ProjectID, task.ID).Order("checked_at DESC, id DESC").Take(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取任务 %s 验收记录: %w", task.ID, err)
	}
	site, err := readCurrentSite(tx, task.ProjectID, c.SiteName, lock)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	c.Changes = c.changes(site, s.instance, requirements(task.Title, task.Description))
	return &c, nil
}

func (s *Store) ListChecks(ctx context.Context, projectID uuid.UUID, taskID, before *uuid.UUID, limit int) ([]Check, *uuid.UUID, error) {
	size, err := normalizePageLimit(limit)
	if err != nil {
		return nil, nil, err
	}
	db := s.db.WithContext(ctx)
	base := db.Model(&Check{}).Where("project_id = ?", projectID)
	if taskID != nil {
		base = base.Where("task_id = ?", *taskID)
	} else {
		base = base.Select("DISTINCT ON (task_id) *").Order("task_id, checked_at DESC, id DESC")
	}
	q := db.Table("(?) AS c", base).Select(`c.*,t.title AS current_title,t.description AS current_description,
  p.host AS current_host,p.updated_at AS current_revision,v.id AS current_version,v.site_id AS current_site,v.artifact_digest AS current_digest`).
		Joins("JOIN work_tasks t ON t.project_id=c.project_id AND t.id=c.task_id").
		Joins("LEFT JOIN project_routes p ON p.project_id=c.project_id AND p.resource=c.site_id::text AND p.static_site_primary").
		Joins("LEFT JOIN static_site_versions v ON v.id=p.static_site_version_id AND v.site_id=c.site_id")
	if before != nil {
		var cursor Check
		err := db.Where("project_id = ? AND id = ?", projectID, *before).Take(&cursor).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, invalid("验收记录游标无效")
		}
		if err != nil {
			return nil, nil, fmt.Errorf("读取验收记录游标: %w", err)
		}
		if taskID != nil && *taskID != cursor.TaskID {
			return nil, nil, invalid("游标与任务不符")
		}
		q = q.Where("(c.checked_at,c.id) < (?,?)", cursor.CheckedAt, cursor.ID)
	}
	var rows []struct {
		Check
		CurrentTitle       string
		CurrentDescription string
		CurrentHost        string
		CurrentRevision    time.Time
		CurrentSite        uuid.UUID
		CurrentVersion     uuid.UUID
		CurrentDigest      string
	}
	if err := q.Order("c.checked_at DESC,c.id DESC").Limit(size + 1).Scan(&rows).Error; err != nil {
		return nil, nil, fmt.Errorf("查询项目 %s 的验收历史: %w", projectID, err)
	}
	var next *uuid.UUID
	if len(rows) > size {
		rows = rows[:size]
		next = &rows[size-1].ID
	}
	checks := make([]Check, 0, len(rows))
	for _, row := range rows {
		c := row.Check
		site := currentSite{SiteID: row.CurrentSite, VersionID: row.CurrentVersion, ArtifactDigest: row.CurrentDigest, Revision: row.CurrentRevision, Host: row.CurrentHost}
		c.Changes = c.changes(site, s.instance, requirements(row.CurrentTitle, row.CurrentDescription))
		checks = append(checks, c)
	}
	return checks, next, nil
}
