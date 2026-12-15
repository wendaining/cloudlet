package workboard

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type ReviewPlan struct {
	Agent   string
	Minutes int
	NextAt  *time.Time
}

func planChanges(goal Goal, actor uuid.UUID, in UpdateGoalInput, updates map[string]any) error {
	if in.StopReviews && in.ReviewPlan != nil {
		return invalid("不能同时启用和停止复查")
	}
	if goal.ReviewNextAt != nil && (goal.OwnerID == nil || *goal.OwnerID != actor) {
		return forbidden("只有目标负责人可以修改已安排复查的目标")
	}
	changingOwner := in.OwnerID != nil && (goal.OwnerID == nil || *in.OwnerID != *goal.OwnerID)
	inactive := in.Status != nil && *in.Status != GoalStatusActive
	if in.StopReviews || changingOwner || inactive {
		if in.ReviewPlan != nil {
			return invalid("请在完成负责人变更或启用目标后安排复查")
		}
		if goal.ReviewNextAt != nil {
			updates["review_agent"] = ""
			updates["review_minutes"] = 0
			updates["review_next_at"] = nil
		}
		return nil
	}
	if goal.ReviewNextAt == nil && in.ReviewPlan == nil {
		return nil
	}
	if goal.OwnerID == nil || *goal.OwnerID != actor {
		return forbidden("只有目标负责人可以安排复查")
	}
	if goal.Status != GoalStatusActive && in.Status == nil {
		return conflict("只有活跃目标可以安排复查")
	}
	outcome, description := goal.Outcome, goal.Description
	if v, ok := updates["outcome"].(string); ok {
		outcome = v
	}
	if v, ok := updates["description"].(string); ok {
		description = v
	}
	if strings.TrimSpace(outcome) == "" {
		return invalid("请先填写目标的验收标准")
	}
	if utf8.RuneCountInString(description)+utf8.RuneCountInString(outcome) > maxKnowledgeBody-1000 {
		return invalid("复查目标的说明和验收标准合计最多 49000 个字符")
	}
	if p := in.ReviewPlan; p != nil {
		if !agentName.MatchString(p.Agent) || strings.HasPrefix(p.Agent, "evaluation-") || p.Minutes < 1 || p.Minutes > 525600 {
			return invalid("复查需要有效的执行端名称和 1 到 525600 分钟的间隔")
		}
		updates["review_agent"] = p.Agent
		updates["review_minutes"] = p.Minutes
		updates["review_next_at"] = gorm.Expr("clock_timestamp()")
		if p.NextAt != nil {
			if p.NextAt.Year() < 2000 || p.NextAt.Year() > 9999 {
				return invalid("首次复查时间超出范围")
			}
			updates["review_next_at"] = p.NextAt.UTC()
		}
	}
	return nil
}

// Missed periods coalesce into one review. Advance on the original cadence,
// independent of how long the preceding task took.
func nextReview(due, now time.Time, minutes int) time.Time {
	interval := time.Duration(minutes) * time.Minute
	return now.Add(interval - now.Sub(due)%interval)
}

func (s *Store) issueReviews(ctx context.Context, tx *gorm.DB, now time.Time) error {
	var goals []Goal
	// A removed or demoted member cannot initiate work in a formerly accessible
	// project. A task still waiting on input holds its own place in the queue.
	err := tx.Raw(`SELECT g.* FROM work_goals g
    JOIN project_members m ON m.project_id=g.project_id AND m.user_id=g.owner_id
    WHERE g.status='active' AND g.review_next_at<=? AND m.role IN ('owner','developer')
    AND NOT EXISTS (
     SELECT 1 FROM work_goal_cycles cycle JOIN work_tasks t ON t.id=cycle.task_id
     WHERE cycle.goal_id=g.id AND t.status NOT IN ('done','closed')
    )
    ORDER BY g.review_next_at,g.id LIMIT 25 FOR SHARE OF m SKIP LOCKED FOR UPDATE OF g SKIP LOCKED`, now).Scan(&goals).Error
	if err != nil {
		return fmt.Errorf("查询到期复查目标: %w", err)
	}
	board := s.withDB(tx)
	for _, g := range goals {
		owner := *g.OwnerID
		cycle := g.ReviewCount + 1
		description := joinDetail(g.Description, "验收标准\n"+g.Outcome)
		if g.ReviewLastTaskID != nil {
			previous, err := s.loadTask(tx, g.ProjectID, *g.ReviewLastTaskID, false)
			if err != nil {
				return err
			}
			description = joinDetail(description, fmt.Sprintf("上次复查 #%d\n%s", previous.Number, firstLine(previous.Outcome+previous.ClosedReason)))
		}
		task, err := board.CreateTask(ctx, g.ProjectID, owner, CreateTaskInput{Title: fmt.Sprintf("第 %d 次复查：%s", cycle, firstLine(g.Title)), Description: description,
			NextStep: "核对当前结果与验收标准，记录实际证据和下一步。", OwnerID: &owner, Tags: g.Tags})
		if err != nil {
			return fmt.Errorf("为目标 %s 创建复查任务: %w", g.ID, err)
		}
		if err := board.LinkGoalTask(ctx, g.ProjectID, g.ID, task.ID, owner); err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO work_goal_cycles(project_id,goal_id,task_id,cycle,scheduled_for)
   VALUES(?,?,?,?,?)`, g.ProjectID, g.ID, task.ID, cycle, *g.ReviewNextAt).Error; err != nil {
			return fmt.Errorf("登记目标 %s 的第 %d 次复查: %w", g.ID, cycle, err)
		}
		if _, err := enqueue(tx, task, owner, g.ReviewAgent, 1, "按目标计划复查"); err != nil {
			return err
		}
		if err := tx.Model(&Goal{}).Where("id=?", g.ID).Updates(map[string]any{
			"review_last_task_id": task.ID, "review_count": cycle, "review_next_at": nextReview(*g.ReviewNextAt, now, g.ReviewMinutes), "updated_at": now, "version": g.Version + 1,
		}).Error; err != nil {
			return fmt.Errorf("更新目标 %s 的复查计划: %w", g.ID, err)
		}
	}
	return nil
}
