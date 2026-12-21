package api

import (
	"time"

	"yreader/backend/internal/service"
)

// The existing error_message display tells the owner how to act without
// reclassifying execution. The claim, attempts, status and results are
// unchanged. A budget expiry does not prove what effects have occurred.
const jobOutcomeGrace = 2 * time.Minute
const overdueJobMessage = "任务已超过预期执行时限，结果尚未确认。可取消此任务记录并核对已有结果；取消不会撤销已经发生的操作。"

func reportOverdueJob(out *Job, now time.Time) {
	if out.Status != "running" || out.StartedAt == nil || out.ErrorMessage != nil {
		return
	}
	window := service.JobExecutionWindow(string(out.Type))
	if window <= 0 || now.Before(out.StartedAt.Add(window+jobOutcomeGrace)) {
		return
	}
	message := overdueJobMessage
	out.ErrorMessage = &message
}
