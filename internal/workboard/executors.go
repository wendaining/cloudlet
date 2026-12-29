package workboard

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Executor struct {
	Agent      string
	LastSeenAt *time.Time
	Recent     bool
	Queued     int
	Running    int
}

// A membership change may also revoke runs and delete contacts. Lock the
// membership first so a concurrent change either commits before this check
// or waits until the claim or renewal has committed.
func lockExecutorMember(tx *gorm.DB, project, actor uuid.UUID) error {
	var allowed bool
	err := tx.Raw(`SELECT role IN ('owner','developer') FROM project_members
		WHERE project_id=? AND user_id=? FOR SHARE`, project, actor).Scan(&allowed).Error
	if err != nil {
		return fmt.Errorf("确认项目 %s 的执行权限: %w", project, err)
	}
	if !allowed {
		return forbidden("执行端需要项目写入权限")
	}
	return nil
}

// Serialize admissions for one dispatcher across all server instances. The
// next READ COMMITTED statement then sees the previous claim's slot in use.
func lockDispatch(tx *gorm.DB, project, actor uuid.UUID) error {
	if err := lockExecutorMember(tx, project, actor); err != nil {
		return err
	}
	if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?),hashtext(?))", project.String(), actor.String()).Error; err != nil {
		return fmt.Errorf("锁定项目 %s 的任务分派: %w", project, err)
	}
	return nil
}

func recordContact(tx *gorm.DB, project, actor uuid.UUID, agent string) error {
	if strings.HasPrefix(agent, "evaluation-") {
		return nil
	}
	err := tx.Exec(`INSERT INTO work_agent_contacts(project_id,user_id,agent) VALUES (?,?,?)
		ON CONFLICT (project_id,user_id,agent) DO UPDATE
		 SET last_seen_at=GREATEST(work_agent_contacts.last_seen_at,EXCLUDED.last_seen_at)`, project, actor, agent).Error
	if err != nil {
		return fmt.Errorf("记录执行端 %s 最近联系: %w", agent, err)
	}
	return nil
}

// A name represents one account's logical queue. Multiple processes may poll
// it. Only an authenticated contact or renewal establishes recent activity.
func (s *Store) Executors(ctx context.Context, project, actor uuid.UUID) ([]Executor, error) {
	var rows []struct {
		Executor   `gorm:"embedded"`
		ObservedAt time.Time
	}
	err := s.db.WithContext(ctx).Raw(`
		WITH queue AS (
			SELECT agent, count(*) FILTER (WHERE state='queued') AS queued,
			    count(*) FILTER (WHERE state='running' AND lease_until>statement_timestamp()) AS running
			FROM work_runs WHERE project_id=? AND requested_by=?
			 AND state IN ('queued','running') AND agent NOT LIKE 'evaluation-%'
			GROUP BY agent
		), contacts AS (
			SELECT agent,last_seen_at FROM work_agent_contacts WHERE project_id=? AND user_id=?
			 AND last_seen_at>statement_timestamp()-interval '24 hours'
		)
		SELECT agent, last_seen_at, COALESCE(queued,0) AS queued, COALESCE(running,0) AS running,
		       statement_timestamp() AS observed_at
		FROM queue FULL JOIN contacts USING(agent) ORDER BY last_seen_at DESC NULLS LAST,agent`, project, actor, project, actor).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("查询项目 %s 的执行端: %w", project, err)
	}
	items := make([]Executor, len(rows))
	for i, row := range rows {
		items[i] = row.Executor
		items[i].Recent = recentContact(row.LastSeenAt, row.ObservedAt)
	}
	return items, nil
}

func recentContact(at *time.Time, now time.Time) bool {
	return at != nil && !at.After(now) && now.Sub(*at) < LeaseDuration
}
