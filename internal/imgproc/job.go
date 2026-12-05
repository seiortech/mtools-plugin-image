package imgproc

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/seiortech/mtools-sdk/job"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

// ImageJob adapts BatchSpec to the mtools-sdk job.Job interface.
type ImageJob struct {
	Spec BatchSpec
}

// Run executes the batch image processing job and reports progress.
func (j ImageJob) Run(ctx context.Context, progress func(job.Progress)) (job.Result, error) {
	if progress == nil {
		progress = func(job.Progress) {}
	}
	if len(j.Spec.Items) == 0 {
		return job.Result{}, ErrEmptyInput
	}

	total := len(j.Spec.Items)
	progress(job.Progress{
		Done:    0,
		Total:   float64(total),
		Unit:    "files",
		Message: fmt.Sprintf("Processing %d image(s)...", total),
	})

	summary, err := ProcessBatch(ctx, j.Spec, func(done, total int, name string) {
		progress(job.Progress{
			Done:    float64(done),
			Total:   float64(total),
			Unit:    "files",
			Message: name,
		})
	})
	if err != nil {
		return job.Result{}, err
	}

	var outputs []string
	var firstErr error
	for _, r := range summary.Results {
		if r.Err != nil && firstErr == nil {
			firstErr = r.Err
		}
		if r.Err == nil && !r.Skipped && r.OutputPath != "" {
			outputs = append(outputs, r.OutputPath)
		}
	}

	if summary.Failed > 0 {
		pluginapi.LoggerFromContext(ctx).Warn("batch finished with partial failures", "component", "job", "succeeded", summary.Succeeded, "failed", summary.Failed)
	}

	if summary.Succeeded == 0 && summary.Skipped == 0 && firstErr != nil {
		return job.Result{}, firstErr
	}

	savedBytes := summary.TotalInputBytes - summary.TotalOutputBytes
	msg := fmt.Sprintf("Processed %d/%d image(s)", summary.Succeeded, total)
	if summary.Skipped > 0 {
		msg += fmt.Sprintf(" (%d skipped)", summary.Skipped)
	}
	if summary.Failed > 0 {
		msg += fmt.Sprintf(" (%d failed)", summary.Failed)
	}
	if savedBytes > 0 {
		msg += fmt.Sprintf(" — saved %s", formatByteCount(savedBytes))
	}
	if len(outputs) == 1 {
		msg += fmt.Sprintf(" -> %s", filepath.Base(outputs[0]))
	}

	return job.Result{
		Outputs: outputs,
		Summary: msg,
	}, nil
}

func formatByteCount(b int64) string {
	if b < 0 {
		return "-" + formatByteCount(-b)
	}
	if b < 1024 {
		return fmt.Sprintf("%d B", b)
	}
	kb := float64(b) / 1024
	if kb < 1024 {
		return fmt.Sprintf("%.1f KB", kb)
	}
	mb := kb / 1024
	if mb < 1024 {
		return fmt.Sprintf("%.2f MB", mb)
	}
	return fmt.Sprintf("%.2f GB", mb/1024)
}
