//go:build integration

package controlplane_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/workboard"
)

func TestWorkActivityFeed(t *testing.T) {
	b := newBoardTest(t)
	first, second := b.create(t, "准备预览"), b.create(t, "检查发布")
	path := func(task apigen.WorkTask) string { return b.base + "/tasks/" + task.Id.String() }
	inbox := b.server.URL + "/api/v1/inbox"
	add := func(task apigen.WorkTask, comment string) apigen.WorkTaskEvent {
		t.Helper()
		var result apigen.WorkTaskEvent
		requestJSON(t, b.owner, "POST", path(task)+"/activity", map[string]string{"summary": comment}, 201, &result)
		return result
	}
	change := func(caller *http.Client, task apigen.WorkTask, action string, through *int64, want int) apigen.WorkTaskWatch {
		t.Helper()
		var state apigen.WorkTaskWatch
		body := apigen.ChangeWorkWatchRequest{Action: apigen.ChangeWorkWatchRequestAction(action), ThroughEventId: through}
		if want != 200 {
			requestJSON(t, caller, "POST", path(task)+"/watch", body, want, nil)
			return state
		}
		requestJSON(t, caller, "POST", path(task)+"/watch", body, want, &state)
		return state
	}
	read := func(caller *http.Client, url string) apigen.WorkActivityFeed {
		t.Helper()
		var page apigen.WorkActivityFeed
		requestJSON(t, caller, "GET", url, nil, 200, &page)
		return page
	}
	count := func(caller *http.Client, want int64) {
		t.Helper()
		var page apigen.WorkInbox
		requestJSON(t, caller, "GET", inbox, nil, 200, &page)
		if page.UnreadUpdates != want {
			t.Fatalf("未读数量 %d，预期 %d", page.UnreadUpdates, want)
		}
	}
	for _, url := range []string{inbox + "/updates", inbox + "/watches", inbox + "/history", b.base + "/activity", path(first) + "/watch"} {
		requestJSON(t, http.DefaultClient, "GET", url, nil, 401, nil)
	}
	for _, url := range []string{inbox + "/updates", inbox + "/watches", inbox + "/history", b.base + "/activity"} {
		requestJSON(t, b.viewer, "GET", url+"?limit=0", nil, 400, nil)
		requestJSON(t, b.viewer, "GET", url+"?limit=101", nil, 400, nil)
	}
	requestJSON(t, b.viewer, "GET", inbox+"/updates?before=-1", nil, 400, nil)
	requestJSON(t, b.outsider, "GET", b.base+"/activity", nil, 404, nil)
	requestJSON(t, b.outsider, "GET", path(first)+"/watch", nil, 404, nil)
	change(b.outsider, first, "watch", nil, 404)
	change(b.viewer, first, "read", nil, 400)
	requestJSON(t, b.viewer, "POST", path(first)+"/watch", map[string]any{"action": "watch", "user_id": b.ownerID}, 400, nil)
	change(b.viewer, apigen.WorkTask{Id: uuid.New()}, "watch", nil, 404)
	old := add(first, "关注前的讨论")
	joined := change(b.viewer, first, "watch", nil, 200)
	if !joined.Watching || joined.SubscribedAt == nil || joined.UnreadCount != 0 || joined.LatestEventId != nil {
		t.Fatalf("关注时读到历史活动 %+v", joined)
	}
	if events := read(b.viewer, inbox+"/updates"); len(events.Items) != 0 {
		t.Fatal(events)
	}
	change(b.viewer, first, "read", &old.Id, 404)
	change(b.viewer, second, "watch", nil, 200)
	var page apigen.WorkWatchPage
	requestJSON(t, b.viewer, "GET", inbox+"/watches?limit=1", nil, 200, &page)
	if len(page.Watches) != 1 || page.Watches[0].TaskId != second.Id || page.NextBefore == nil || *page.NextBefore != second.Id {
		t.Fatal(page)
	}
	var more apigen.WorkWatchPage
	requestJSON(t, b.viewer, "GET", inbox+"/watches?before="+page.NextBefore.String(), nil, 200, &more)
	if len(more.Watches) != 1 || more.Watches[0].TaskId != first.Id || more.NextBefore != nil {
		t.Fatal(more)
	}
	requestJSON(t, b.owner, "GET", inbox+"/watches?before="+page.NextBefore.String(), nil, 400, nil)
	e1 := add(first, "收到文件")
	e2 := add(second, "核对目录")
	e3 := add(first, "完成检查")
	again := change(b.viewer, first, "watch", nil, 200)
	if again.UnreadCount != 2 || again.LatestEventId == nil || *again.LatestEventId != e3.Id || !again.SubscribedAt.Equal(*joined.SubscribedAt) {
		t.Fatal(again)
	}
	count(b.viewer, 3)
	count(b.owner, 0)
	change(b.owner, first, "watch", nil, 200)
	if d := b.detail(t, first.Id); d.Task.Version != first.Version || len(d.Activity) != 4 {
		t.Fatalf("个人关注改变了任务: %+v", d.Task)
	}
	older := read(b.viewer, inbox+"/updates?limit=2")
	if len(older.Items) != 2 || older.Items[0].Event.Id != e3.Id || older.Items[1].Event.Id != e2.Id || older.NextBefore == nil || *older.NextBefore != e2.Id {
		t.Fatal(older)
	}
	e4 := add(first, "再次核对")
	count(b.owner, 1)
	last := read(b.viewer, fmt.Sprintf("%s/updates?before=%d&limit=2", inbox, *older.NextBefore))
	if len(last.Items) != 1 || last.Items[0].Event.Id != e1.Id || last.NextBefore != nil {
		t.Fatal(last)
	}
	if !last.Items[0].Unread || last.Items[0].TaskNumber != first.Number || last.Items[0].Event.ActorEmail == nil {
		t.Fatal(last)
	}
	change(b.viewer, first, "read", &e2.Id, 404)
	change(b.viewer, first, "read", new(e4.Id+1), 404)
	change(b.owner, first, "read", &e1.Id, 404)
	for _, id := range []int64{e3.Id, e3.Id, e1.Id} {
		state := change(b.viewer, first, "read", &id, 200)
		if state.UnreadCount != 1 || state.LatestEventId == nil || *state.LatestEventId != e4.Id {
			t.Fatal(state)
		}
	}
	count(b.viewer, 2)
	count(b.owner, 1)
	unread := read(b.viewer, inbox+"/updates?unread_only=true")
	if len(unread.Items) != 2 || unread.Items[0].Event.Id != e4.Id || unread.Items[1].Event.Id != e2.Id {
		t.Fatal(unread)
	}
	all := read(b.viewer, inbox+"/updates")
	if len(all.Items) != 4 || all.Items[1].Unread || all.Items[3].Unread {
		t.Fatal(all)
	}
	for range 2 {
		if state := change(b.viewer, first, "unwatch", nil, 200); state.Watching || state.UnreadCount > 0 || state.LatestEventId != nil {
			t.Fatal(state)
		}
	}
	add(first, "未关注期间")
	if state := change(b.viewer, first, "watch", nil, 200); state.UnreadCount > 0 || state.LatestEventId != nil {
		t.Fatal(state)
	}
	change(b.viewer, first, "read", &e4.Id, 404)
	count(b.viewer, 1)

	viewer := boardMCP(t, b, b.viewer)
	payload := map[string]any{"project_id": b.project, "task_id": second.Id}
	var watched apigen.WorkTaskWatch
	viewer("get_task_watch", payload, &watched)
	if !watched.Watching || watched.UnreadCount != 1 {
		t.Fatal(watched)
	}
	var watchedList apigen.WorkWatchPage
	viewer("list_watched_tasks", map[string]any{}, &watchedList)
	if len(watchedList.Watches) != 2 {
		t.Fatal(watchedList)
	}
	payload["action"] = "read"
	payload["through_event_id"] = e2.Id
	viewer("change_task_watch", payload, &watched)
	if watched.UnreadCount != 0 {
		t.Fatal(watched)
	}
	count(b.viewer, 0)

	// A replay of the same persisted event is a single notification.
	run := b.queue(t, second, 0)
	claim := b.claim(t, true)
	target := b.base + "/runs/" + run.Id.String() + "/events"
	report := map[string]any{"kind": "checkpoint", "summary": "已验证发布", "lease_token": *claim.LeaseToken, "replay_key": uuid.New()}
	var saved apigen.WorkTaskEvent
	for range 2 {
		requestJSON(t, b.owner, "POST", target, report, 200, &saved)
	}
	report["kind"], report["replay_key"] = "tool", uuid.New()
	requestJSON(t, b.owner, "POST", target, report, 200, nil)
	var updates, projectEvents apigen.WorkActivityFeed
	viewer("list_watched_updates", map[string]any{"unread_only": true}, &updates)
	if len(updates.Items) != 3 || updates.Items[0].Event.Id != saved.Id || updates.Items[0].Event.RunId == nil || *updates.Items[0].Event.RunId != run.Id {
		t.Fatalf("检查点与工具事件过滤错误: %+v", updates)
	}
	viewer("list_project_activity", map[string]any{"project_id": b.project, "limit": 2}, &projectEvents)
	if len(projectEvents.Items) != 2 || projectEvents.Items[0].Event.Kind != "tool" || projectEvents.Items[1].Event.Id != saved.Id || projectEvents.NextBefore == nil {
		t.Fatal(projectEvents)
	}
	if more := read(b.viewer, fmt.Sprintf("%s/activity?before=%d&limit=1", b.base, *projectEvents.NextBefore)); len(more.Items) != 1 || more.Items[0].Event.Kind != "run_started" {
		t.Fatal(more)
	}
	count(b.viewer, 3)
	requestJSON(t, b.owner, "POST", b.base+"/runs/"+run.Id.String()+"/cancel", map[string]string{"reason": "结束本轮检查"}, 200, nil)

	ask := func(title string, recipient uuid.UUID) apigen.WorkRequest {
		t.Helper()
		var q apigen.WorkRequest
		requestJSON(t, b.owner, "POST", path(first)+"/requests", map[string]any{"kind": "question", "recipient_id": recipient, "title": title, "body": "请核对交付物", "blocking": false}, 201, &q)
		return q
	}
	question := ask("采用哪个版本", b.viewerID)
	for range 2 {
		requestJSON(t, b.viewer, "POST", b.base+"/requests/"+question.Id.String()+"/answer", map[string]string{"answer": "已验收的版本"}, 200, nil)
	}
	withdrawn := ask("请补充说明", b.viewerID)
	requestJSON(t, b.owner, "POST", b.base+"/requests/"+withdrawn.Id.String()+"/withdraw", map[string]string{"reason": "已有说明"}, 200, nil)
	other := ask("单独核对", b.ownerID)
	requestJSON(t, b.owner, "POST", b.base+"/requests/"+other.Id.String()+"/answer", map[string]string{"answer": "已完成"}, 200, nil)
	var history apigen.WorkRequestHistory
	viewer("list_inbox_history", map[string]any{"limit": 1}, &history)
	if len(history.Requests) != 1 || history.Requests[0].Request.Id != withdrawn.Id || history.Requests[0].Request.Status != "withdrawn" || history.NextBefore == nil {
		t.Fatal(history)
	}
	var earlier apigen.WorkRequestHistory
	requestJSON(t, b.viewer, "GET", inbox+"/history?before="+history.NextBefore.String(), nil, 200, &earlier)
	if len(earlier.Requests) != 1 || earlier.Requests[0].Request.Id != question.Id || earlier.Requests[0].Request.Answer != "已验收的版本" || earlier.NextBefore != nil {
		t.Fatal(earlier)
	}
	requestJSON(t, b.viewer, "GET", inbox+"/history?before="+other.Id.String(), nil, 400, nil)
	decisions := read(b.viewer, b.base+"/activity?decisions_only=true")
	if len(decisions.Items) != 6 {
		t.Fatal(decisions)
	}
	for i, item := range decisions.Items {
		if item.Event.TaskId != first.Id || item.Unread || i > 0 && item.Event.Id >= decisions.Items[i-1].Event.Id {
			t.Fatalf("项目请求活动顺序错误: %+v", decisions)
		}
	}
	if err := b.store.RemoveProjectMember(t.Context(), b.project.String(), b.viewerID.String()); err != nil {
		t.Fatal(err)
	}
	count(b.viewer, 0)
	if feed := read(b.viewer, inbox+"/updates"); len(feed.Items) > 0 {
		t.Fatal(feed)
	}
	requestJSON(t, b.viewer, "GET", inbox+"/history", nil, 200, &history)
	if len(history.Requests) != 0 {
		t.Fatal(history)
	}
	requestJSON(t, b.viewer, "GET", inbox+"/watches", nil, 200, &watchedList)
	if len(watchedList.Watches) != 0 {
		t.Fatal(watchedList)
	}
	requestJSON(t, b.viewer, "GET", b.base+"/activity", nil, 404, nil)
	change(b.viewer, first, "watch", nil, 404)
	if err := b.store.UpsertProjectMember(t.Context(), b.project.String(), b.viewerID.String(), "viewer"); err != nil {
		t.Fatal(err)
	}
	count(b.viewer, 0)
	requestJSON(t, b.viewer, "GET", inbox+"/watches", nil, 200, &watchedList)
	if len(watchedList.Watches) != 0 {
		t.Fatal("重新加入项目后恢复了旧订阅")
	}
}

func TestWorkWatchAcrossProjects(t *testing.T) {
	b := newBoardTest(t)
	ctx := t.Context()
	task := b.create(t, "项目中的第一项任务")
	other := createProject(t, ctx, b.store, b.ownerID.String(), "第二个项目")
	if err := b.store.UpsertProjectMember(ctx, other.String(), b.viewerID.String(), "viewer"); err != nil {
		t.Fatal(err)
	}
	store, err := workboard.NewStore(b.store.DB, "integration")
	if err != nil {
		t.Fatal(err)
	}
	extra, err := store.CreateTask(ctx, other, b.ownerID, workboard.CreateTaskInput{Title: "第二个项目的任务"})
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []struct{ project, task uuid.UUID }{{b.project, task.Id}, {other, extra.ID}} {
		if _, err := store.ChangeWatch(ctx, ref.project, ref.task, b.viewerID, workboard.WatchInput{Action: "watch"}); err != nil {
			t.Fatal(err)
		}
	}
	old, err := store.AddTaskActivity(ctx, b.project, task.Id, b.ownerID, "第一条进展", "")
	if err != nil {
		t.Fatal(err)
	}
	newer, err := store.AddTaskActivity(ctx, b.project, task.Id, b.ownerID, "后续进展", "")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := store.AddTaskActivity(ctx, other, extra.ID, b.ownerID, "另一项目的进展", "")
	if err != nil {
		t.Fatal(err)
	}
	requestJSON(t, b.viewer, "POST", b.base+"/tasks/"+task.Id.String()+"/watch", map[string]any{"action": "read", "through_event_id": foreign.ID}, 404, nil)
	var project, private apigen.WorkActivityFeed
	requestJSON(t, b.viewer, "GET", b.base+"/activity", nil, 200, &project)
	if len(project.Items) != 3 || project.Items[0].Event.Id != newer.ID {
		t.Fatal(project)
	}
	inbox := b.server.URL + "/api/v1/inbox/updates?unread_only=true"
	requestJSON(t, b.viewer, "GET", inbox, nil, 200, &private)
	if len(private.Items) != 3 || private.Items[0].Event.Id != foreign.ID || private.Items[1].Event.Id != newer.ID {
		t.Fatal(private)
	}

	// Each tab acknowledges only the event it has observed. A slower response
	// must not retract the other tab's read cursor or hide a new event.
	results := make(chan error, 3)
	start := make(chan struct{})
	for _, id := range []int64{old.ID, newer.ID} {
		go func() {
			<-start
			_, err := store.ChangeWatch(ctx, b.project, task.Id, b.viewerID, workboard.WatchInput{Action: "read", ThroughEventID: &id})
			results <- err
		}()
	}
	go func() {
		<-start
		_, err := store.AddTaskActivity(ctx, b.project, task.Id, b.ownerID, "新的通知", "")
		results <- err
	}()
	close(start)
	for range 3 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	requestJSON(t, b.viewer, "GET", inbox, nil, 200, &private)
	if len(private.Items) != 2 || private.Items[0].Event.Summary != "新的通知" || private.Items[1].Event.Id != foreign.ID {
		t.Fatal(private)
	}
	if err := b.store.RemoveProjectMember(ctx, b.project.String(), b.viewerID.String()); err != nil {
		t.Fatal(err)
	}
	requestJSON(t, b.viewer, "GET", inbox, nil, 200, &private)
	if len(private.Items) != 1 || private.Items[0].Event.Id != foreign.ID {
		t.Fatal(private)
	}
}

func TestWorkWatchedDecisions(t *testing.T) {
	b := newBoardTest(t)
	task := b.create(t, "检查交接")
	path := b.base + "/tasks/" + task.Id.String()
	inbox := b.server.URL + "/api/v1/inbox"
	for _, caller := range []*http.Client{b.viewer, b.owner} {
		requestJSON(t, caller, "POST", path+"/watch", map[string]string{"action": "watch"}, 200, nil)
	}
	ask := func(title string) apigen.WorkRequest {
		t.Helper()
		var item apigen.WorkRequest
		requestJSON(t, b.owner, "POST", path+"/requests", map[string]any{"kind": "decision", "recipient_id": b.viewerID, "title": title, "body": "选择交付物", "blocking": true}, 201, &item)
		return item
	}
	check := func(caller *http.Client, want int) {
		t.Helper()
		var summary apigen.WorkInbox
		var state apigen.WorkTaskWatch
		var watches apigen.WorkWatchPage
		var updates apigen.WorkActivityFeed
		requestJSON(t, caller, "GET", inbox, nil, 200, &summary)
		requestJSON(t, caller, "GET", path+"/watch", nil, 200, &state)
		requestJSON(t, caller, "GET", inbox+"/watches", nil, 200, &watches)
		requestJSON(t, caller, "GET", inbox+"/updates?unread_only=true", nil, 200, &updates)
		if len(watches.Watches) != 1 || len(updates.Items) != want || state.UnreadCount != int64(want) || summary.UnreadUpdates != int64(want) || watches.Watches[0].UnreadCount != int64(want) {
			t.Fatalf("期望 %d 条未读，收件箱 %d，任务 %d，关注列表 %+v，未读活动 %+v", want, summary.UnreadUpdates, state.UnreadCount, watches.Watches, updates.Items)
		}
	}
	first := ask("采用哪个版本")
	requestJSON(t, b.viewer, "POST", b.base+"/requests/"+first.Id.String()+"/answer", map[string]string{"answer": "已验收的版本"}, 200, nil)
	check(b.viewer, 1)
	check(b.owner, 3)
	second := ask("更新发布渠道")
	requestJSON(t, b.owner, "POST", b.base+"/requests/"+second.Id.String()+"/withdraw", map[string]string{"reason": "沿用原渠道"}, 200, nil)
	check(b.owner, 4)
	check(b.viewer, 4)
	var feed apigen.WorkActivityFeed
	requestJSON(t, b.viewer, "GET", inbox+"/updates", nil, 200, &feed)
	if len(feed.Items) != 6 || feed.Items[3].Event.Kind != "decision_resolved" || feed.Items[3].Unread || feed.Items[4].Event.Kind != "request_answered" || feed.Items[4].Unread {
		t.Fatalf("个人更新应保留本人的操作历史并标记为已读: %+v", feed.Items)
	}
}
