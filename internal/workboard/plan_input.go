package workboard

import (
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
)

const (
	maxPlanTasks  = 200
	maxPlanAgents = 32
	maxPlanEdges  = 2000
)

type CreatePlanInput struct {
	RequestID    uuid.UUID
	Title        string
	Instructions string
	Agents       []string
	MaxParallel  int
	Paused       bool
	Tasks        []PlanTaskInput
}

type PlanTaskInput struct {
	AssigneeID      *uuid.UUID `json:",omitempty"`
	Key             string
	TaskID          *uuid.UUID
	ExpectedVersion int
	Title           string
	Description     string
	Priority        string
	Agent           string
	Review          bool
	DependsOn       []string
}

func validExecutorName(name string) bool {
	return agentName.MatchString(name) && !strings.HasPrefix(name, "evaluation-")
}

func (in CreatePlanInput) validate() error {
	if in.RequestID == uuid.Nil {
		return invalid("请提供任务组请求编号")
	}
	if _, err := normalizeText(in.Title, "任务组名称", 1, 200); err != nil {
		return err
	}
	if _, err := normalizeText(in.Instructions, "共同要求", 0, 4000); err != nil {
		return err
	}
	if in.MaxParallel < 1 || in.MaxParallel > maxPlanAgents {
		return invalid("并发上限需要在 1 到 %d 之间", maxPlanAgents)
	}
	if len(in.Agents) == 0 || len(in.Agents) > maxPlanAgents {
		return invalid("请选择 1 到 %d 个执行端", maxPlanAgents)
	}
	for i, agent := range in.Agents {
		if !validExecutorName(agent) || slices.Contains(in.Agents[:i], agent) {
			return invalid("执行端 %q 名称无效或重复", agent)
		}
	}
	if len(in.Tasks) == 0 || len(in.Tasks) > maxPlanTasks {
		return invalid("每组需要 1 到 %d 项任务", maxPlanTasks)
	}
	keys := make(map[string]bool, len(in.Tasks))
	existing := make(map[uuid.UUID]bool)
	for _, task := range in.Tasks {
		if !agentName.MatchString(task.Key) || keys[task.Key] {
			return invalid("任务标识 %q 无效或重复", task.Key)
		}
		keys[task.Key] = true
		if task.AssigneeID != nil && (*task.AssigneeID == uuid.Nil || task.Agent != "") {
			return invalid("任务 %s 请指定有效成员，由本人选择执行端", task.Key)
		}
		if task.Agent != "" && !slices.Contains(in.Agents, task.Agent) {
			return invalid("任务 %s 的执行端 %q 不在本组", task.Key, task.Agent)
		}
		if task.TaskID != nil {
			if *task.TaskID == uuid.Nil || existing[*task.TaskID] || task.ExpectedVersion < 1 {
				return invalid("已有任务 %s 的编号重复或版本无效", task.Key)
			}
			if task.Title != "" || task.Description != "" || task.Priority != "" {
				return invalid("请在任务详情中编辑已有任务 %s", task.Key)
			}
			existing[*task.TaskID] = true
			continue
		}
		if task.ExpectedVersion != 0 {
			return invalid("新任务 %s 不能指定版本", task.Key)
		}
		if _, err := normalizeText(task.Title, "任务标题", 1, 200); err != nil {
			return fmt.Errorf("任务 %s: %w", task.Key, err)
		}
		if _, err := normalizeText(task.Description, "任务说明", 0, maxKnowledgeBody); err != nil {
			return fmt.Errorf("任务 %s: %w", task.Key, err)
		}
		if task.Priority != "" && !validPriority(task.Priority) {
			return invalid("任务 %s 的优先级无效", task.Key)
		}
	}
	return validatePlanDependencies(in.Tasks, keys)
}

// Validate the submitted graph before taking locks. Existing tasks may also
// have edges outside this graph, checked under the project dependency lock.
func validatePlanDependencies(tasks []PlanTaskInput, keys map[string]bool) error {
	dependents := make(map[string][]string)
	remaining := make(map[string]int)
	var ready []string
	edges := 0
	for _, task := range tasks {
		edges += len(task.DependsOn)
		if edges > maxPlanEdges {
			return invalid("每组最多支持 %d 条依赖", maxPlanEdges)
		}
		if len(task.DependsOn) == 0 {
			ready = append(ready, task.Key)
		}
		seen := make(map[string]bool)
		for _, key := range task.DependsOn {
			if !keys[key] || seen[key] || key == task.Key {
				return invalid("任务 %s 的前置任务 %q 无效或重复", task.Key, key)
			}
			seen[key] = true
			dependents[key] = append(dependents[key], task.Key)
			remaining[task.Key]++
		}
	}
	for i := 0; i < len(ready); i++ {
		for _, child := range dependents[ready[i]] {
			remaining[child]--
			if remaining[child] == 0 {
				ready = append(ready, child)
			}
		}
	}
	if len(ready) != len(tasks) {
		return ErrDependencyCycle
	}
	return nil
}
