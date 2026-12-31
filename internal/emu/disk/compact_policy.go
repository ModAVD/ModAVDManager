package disk

import (
	"context"
	"fmt"
	"math"
	"os"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// QemuImgContext returns a cancelable context with budget as deadline when budget > 0.
func QemuImgContext(ctx context.Context, budget time.Duration) (context.Context, context.CancelFunc) {
	if budget <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, budget)
}

// QemuImgTimeoutText formats a qemu-img budget duration for user-facing error messages.
func QemuImgTimeoutText(budget time.Duration) string {
	if budget >= time.Hour {
		hours, minutes := budget/time.Hour, budget%time.Hour/time.Minute
		if minutes > 0 {
			return fmt.Sprintf("%d 小时 %d 分钟", hours, minutes)
		}
		return fmt.Sprintf("%d 小时", hours)
	}
	if budget >= time.Minute {
		return fmt.Sprintf("%d 分钟", budget/time.Minute)
	}
	if budget >= time.Second {
		return fmt.Sprintf("%d 秒", budget/time.Second)
	}
	return budget.String()
}

// CompactTimeout allows 1 MiB/s of aggregate I/O, plus five minutes for setup.
func CompactTimeout(virtual, allocated, onDisk int64, passes int64, floor time.Duration) time.Duration {
	work := max(virtual, allocated, onDisk)
	if virtual <= 0 || work <= 0 {
		return 0
	}
	const rate = int64(1 << 20)
	seconds := work / rate
	if work%rate != 0 {
		seconds++
	}
	const setup = int64(5 * 60)
	const maxSeconds = math.MaxInt64 / int64(time.Second)
	if seconds > (maxSeconds-setup)/passes {
		return time.Duration(math.MaxInt64)
	}
	return max(floor, time.Duration(seconds*passes+setup)*time.Second)
}

// CompactBenefit computes the optimistic reclaimable estimate and skip threshold (max(16 MiB, 1%)).
func CompactBenefit(before int64, allocated *int64) (estimate *int64, threshold int64) {
	threshold = max(16<<20, before/100)
	if allocated != nil {
		n := Reclaimable(before, *allocated)
		estimate = &n
	}
	return
}

// CheckedCompactAllocation validates external qemu-img counts before multiplication.
func CheckedCompactAllocation(clusters, clusterBytes int64) (int64, error) {
	if clusters < 0 || clusterBytes <= 0 || clusters > math.MaxInt64/clusterBytes {
		return 0, errs.New(errs.Internal, "无法确定数据盘实际占用的空间，不能整理")
	}
	return clusters * clusterBytes, nil
}

// CompactRequiredSpace computes the minimum free host space needed for an overlay rewrite.
func CompactRequiredSpace(allocated int64) (int64, error) {
	if allocated > math.MaxInt64-allocated/20-CompactSpaceSlack {
		return 0, errs.New(errs.Unsupported, "无法计算整理数据盘需要的空间")
	}
	return allocated + allocated/20 + CompactSpaceSlack, nil
}

// CompactResult builds a DiskCompactResult preserving non-negative FreedBytes and signed OnDiskDeltaBytes.
func CompactResult(i int, overlay string, before, after int64, estimate *int64, threshold int64, skipped bool) *CompactOutcome {
	return &CompactOutcome{
		Index: i, Overlay: overlay, BeforeOnDiskBytes: before, AfterOnDiskBytes: after,
		FreedBytes: Reclaimable(before, after), OnDiskDeltaBytes: after - before,
		Skipped: skipped, EstimatedReclaimableBytes: estimate, ReclaimThresholdBytes: threshold,
	}
}

// CompactImageChanged means the original or the verified copy could no longer be identified.
const CompactImageChanged = "compact_image_changed"

func compactFileInfo(path string) (os.FileInfo, error) {
	f, err := host.OpenStableRead(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return st, CheckCompactOverlayLinks(path, st)
}

func replaceCompacted(ctx context.Context, overlay string, original os.FileInfo, tmp string, copyInfo os.FileInfo) (int64, error) {
	checkFile := func(path string, want os.FileInfo) error {
		got, err := compactFileInfo(path)
		if err != nil {
			return err
		}
		if !os.SameFile(got, want) || got.Size() != want.Size() || !got.ModTime().Equal(want.ModTime()) {
			return os.ErrInvalid
		}
		return nil
	}
	check := func() error {
		if err := checkFile(tmp, copyInfo); err != nil {
			return err
		}
		return checkFile(overlay, original)
	}
	var after int64
	err := root.RetryRename(ctx, func() error {
		var err error
		after, err = CompactHostBytes(tmp)
		if err != nil {
			return err
		}
		if err := check(); err != nil {
			return err
		}
		if err := contract.CtxErr(ctx); err != nil {
			return err
		}
		return host.ReplaceFileDurable(tmp, overlay)
	})
	if err != nil {
		// A writer may have taken ownership during the last attempt or the cancellation wait.
		if changed := check(); changed != nil {
			e := errs.Wrap(errs.Busy, changed, "整理期间数据盘或副本可能已变化，未继续替换")
			return 0, errs.WithDetail(e, errs.Reason, CompactImageChanged)
		}
		if canceled := contract.CtxErr(ctx); canceled != nil {
			return 0, canceled
		}
	}
	return after, err
}
