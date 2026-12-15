package controlplane

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/workboard"
)

func watchResponse(w workboard.TaskWatch) apigen.WorkTaskWatch {
	return apigen.WorkTaskWatch{
		ProjectId: w.ProjectID, TaskId: w.TaskID, ProjectName: w.ProjectName, TaskNumber: w.TaskNumber, TaskTitle: w.TaskTitle,
		Watching: w.Watching, SubscribedAt: w.SubscribedAt, UnreadCount: w.UnreadCount, LatestEventId: w.LatestEventID,
	}
}

func (h *handler) GetWorkWatch(c *gin.Context, projectID, taskID uuid.UUID) {
	user, _, _, ok := h.workProjectAccess(c, projectID)
	if !ok || !h.workboardAvailable(c) {
		return
	}
	state, err := h.workboard.GetWatch(c.Request.Context(), projectID, taskID, uuid.MustParse(user.ID))
	if err != nil {
		h.workError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, watchResponse(state))
}

func (h *handler) ChangeWorkWatch(c *gin.Context, projectID, taskID uuid.UUID) {
	user, _, _, ok := h.workProjectAccess(c, projectID)
	var body apigen.ChangeWorkWatchRequest
	if !ok || !h.workboardAvailable(c) || !decodeWorkBody(c, &body) {
		return
	}
	state, err := h.workboard.ChangeWatch(c.Request.Context(), projectID, taskID, uuid.MustParse(user.ID), workboard.WatchInput{
		Action: string(body.Action), ThroughEventID: body.ThroughEventId,
	})
	if err != nil {
		h.workError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, watchResponse(state))
}

func feedLimit(c *gin.Context, value *int) (int, bool) {
	if value == nil {
		return 0, true
	}
	if *value < 1 {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "每页至少一条记录"})
		return 0, false
	}
	return *value, true
}

func (h *handler) ListWorkWatches(c *gin.Context, params apigen.ListWorkWatchesParams) {
	user, ok := h.currentUser(c)
	if !ok || !h.workboardAvailable(c) {
		return
	}
	limit, ok := feedLimit(c, params.Limit)
	if !ok {
		return
	}
	items, next, err := h.workboard.ListWatches(c.Request.Context(), uuid.MustParse(user.ID), params.Before, limit)
	if err != nil {
		h.workError(c, err)
		return
	}
	out := apigen.WorkWatchPage{Watches: make([]apigen.WorkTaskWatch, len(items)), NextBefore: next}
	for i, item := range items {
		out.Watches[i] = watchResponse(item)
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, out)
}

func (h *handler) ListWorkInboxHistory(c *gin.Context, params apigen.ListWorkInboxHistoryParams) {
	user, ok := h.currentUser(c)
	if !ok || !h.workboardAvailable(c) {
		return
	}
	limit, ok := feedLimit(c, params.Limit)
	if !ok {
		return
	}
	items, next, err := h.workboard.InboxHistory(c.Request.Context(), uuid.MustParse(user.ID), params.Before, limit)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, apigen.WorkRequestHistory{Requests: inboxRequestResponses(items), NextBefore: next})
}

func (h *handler) ListWorkProjectActivity(c *gin.Context, projectID uuid.UUID, params apigen.ListWorkProjectActivityParams) {
	user, _, _, ok := h.workProjectAccess(c, projectID)
	if !ok || !h.workboardAvailable(c) {
		return
	}
	h.sendActivity(c, uuid.MustParse(user.ID), &projectID, params.Before, params.Limit, workboard.FeedOptions{DecisionsOnly: boolValue(params.DecisionsOnly)})
}

func (h *handler) ListWorkUpdates(c *gin.Context, params apigen.ListWorkUpdatesParams) {
	user, ok := h.currentUser(c)
	if !ok || !h.workboardAvailable(c) {
		return
	}
	h.sendActivity(c, uuid.MustParse(user.ID), nil, params.Before, params.Limit, workboard.FeedOptions{UnreadOnly: boolValue(params.UnreadOnly)})
}

func (h *handler) sendActivity(c *gin.Context, userID uuid.UUID, projectID *uuid.UUID, before *int64, limit *int, in workboard.FeedOptions) {
	if before != nil {
		if *before <= 0 {
			c.JSON(http.StatusBadRequest, apigen.Error{Message: "分页编号必须为正数"})
			return
		}
		in.Before = *before
	}
	size, ok := feedLimit(c, limit)
	if !ok {
		return
	}
	in.Limit = size
	items, next, err := h.workboard.ActivityFeed(c.Request.Context(), userID, projectID, in)
	if err != nil {
		h.workError(c, err)
		return
	}
	out := apigen.WorkActivityFeed{Items: make([]apigen.WorkFeedItem, len(items)), NextBefore: next}
	for i, item := range items {
		out.Items[i] = apigen.WorkFeedItem{
			Event: workTaskEventResponse(item.TaskEvent), ProjectName: item.ProjectName, TaskNumber: item.TaskNumber,
			TaskTitle: item.TaskTitle, Unread: item.Unread,
		}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, out)
}
