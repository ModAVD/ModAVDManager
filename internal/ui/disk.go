package ui

import (
	"context"
	"fmt"
	"net/http"

	"modavd/internal/emu"
)

// handleDiskInfo is GET /api/instances/{i}/disk: the data disk's sizes and sparse attribute, read once when the
// instance page asks for the details (the list poll never runs it). It is DiskDetails, not the CLI's full check: no
// start lock and no qemu-img, so it cannot hold up a boot.
func (s *server) handleDiskInfo(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	res, err := s.mgr.DiskDetails(r.Context(), i)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleDiskCompact is POST /api/instances/{i}/disk-compact: rewrites the shut-down instance's data disk file without
// the freed clusters. Long rewrites can be canceled through the job's cancel action.
func (s *server) handleDiskCompact(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok || !decode(w, r, &struct{}{}) {
		return
	}
	s.respondJob(w)(s.startJob(kindDiskCompact, i, func(ctx context.Context, j *job, b backend) (any, error) {
		s.setProgress(j, jobProgress{Step: "disk_compact", Message: fmt.Sprintf("实例 %d 正在检查并整理磁盘", i)})
		res, err := b.DiskCompact(ctx, i)
		if err != nil {
			return nil, err
		}
		message := fmt.Sprintf("实例 %d 已整理磁盘，释放 %s", i, humanBytes(res.FreedBytes))
		if res.Skipped {
			message = fmt.Sprintf("实例 %d 可回收空间不足 %s，已跳过重写", i, humanBytes(res.ReclaimThresholdBytes))
		} else if res.AfterOnDiskBytes > res.BeforeOnDiskBytes {
			message = fmt.Sprintf("实例 %d 已整理磁盘，占用增加 %s", i, humanBytes(res.AfterOnDiskBytes-res.BeforeOnDiskBytes))
		}
		s.setProgress(j, jobProgress{Step: "done", Message: message, Done: progressTotal, Total: progressTotal})
		return res, nil
	}))
}

// handleDiskReclaim is POST /api/instances/{i}/disk-reclaim: the whole manual reclaim
// (boot if off, trim, wait for vold, shut down, compact, bring a running instance back).
// yes lets it shut a running instance down. Long steps can be canceled through the job.
func (s *server) handleDiskReclaim(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	var req struct {
		Yes bool `json:"yes"`
	}
	if !decode(w, r, &req) {
		return
	}
	s.respondJob(w)(s.startJob(kindDiskReclaim, i, func(ctx context.Context, j *job, b backend) (any, error) {
		s.setProgress(j, jobProgress{Step: "reclaim", Message: fmt.Sprintf("实例 %d 正在回收并整理磁盘", i)})
		res, err := b.DiskReclaim(ctx, i, emu.DiskReclaimOptions{Yes: req.Yes, Progress: s.progressFn(j)})
		if err != nil {
			return res, err
		}
		message := fmt.Sprintf("实例 %d 回收并整理完成", i)
		if c := res.Compact; c != nil {
			switch {
			case c.Skipped && res.TrimConfirmed:
				message = fmt.Sprintf("实例 %d 回收完成，没有多少可回收空间（不足 %s），已跳过重写", i, humanBytes(c.ReclaimThresholdBytes))
			case c.Skipped:
				message = fmt.Sprintf("实例 %d 回收没确认完成，可回收空间不足 %s，已跳过重写", i, humanBytes(c.ReclaimThresholdBytes))
			case c.AfterOnDiskBytes > c.BeforeOnDiskBytes:
				message = fmt.Sprintf("实例 %d 回收并整理完成，占用增加 %s", i, humanBytes(c.AfterOnDiskBytes-c.BeforeOnDiskBytes))
			default:
				message = fmt.Sprintf("实例 %d 回收并整理完成，释放 %s", i, humanBytes(c.FreedBytes))
			}
		}
		if res.TrimTimedOut || res.TrimMessage != "" {
			message += "（回收没确认完成）"
		}
		s.setProgress(j, jobProgress{Step: "done", Message: message, Done: progressTotal, Total: progressTotal})
		return res, nil
	}))
}

// humanBytes is a size for a message: "1.5 GB", "320 MB", "12 KB".
func humanBytes(n int64) string {
	const k = 1024
	switch {
	case n >= k*k*k:
		return fmt.Sprintf("%.1f GB", float64(n)/(k*k*k))
	case n >= k*k:
		return fmt.Sprintf("%.0f MB", float64(n)/(k*k))
	case n >= k:
		return fmt.Sprintf("%.0f KB", float64(n)/k)
	}
	return fmt.Sprintf("%d B", n)
}
