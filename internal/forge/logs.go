package forge

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
)

const (
	maxLogFiles       = 100
	maxUncompressed   = 8 << 20
	maxArchiveEntries = 500
)

func isZip(data []byte, contentType string) bool {
	return bytes.HasPrefix(data, []byte("PK\x03\x04")) || strings.Contains(strings.ToLower(contentType), "zip")
}

func decodeLogArchive(data []byte, contentType string) ([]LogFile, error) {
	if !isZip(data, contentType) {
		return []LogFile{{Name: "logs.txt", Content: cleanLogText(string(data))}}, nil
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("open logs archive: %w", err)
	}
	if len(zr.File) > maxArchiveEntries {
		return nil, fmt.Errorf("logs archive has too many entries (%d)", len(zr.File))
	}
	files := make([]LogFile, 0, len(zr.File))
	var total int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if len(files) >= maxLogFiles {
			break
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("open %s in logs archive: %w", f.Name, err)
		}
		if total >= maxUncompressed {
			break
		}
		remaining := int64(maxUncompressed) - total
		content, readErr := io.ReadAll(io.LimitReader(rc, remaining))
		closeErr := rc.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read %s in logs archive: %w", f.Name, readErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("close %s in logs archive: %w", f.Name, closeErr)
		}
		if len(content) == 0 {
			continue
		}
		total += int64(len(content))
		files = append(files, LogFile{Name: f.Name, Content: cleanLogText(string(content))})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return files, nil
}

func cleanLogText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\x00", "")
}

func formatLogFiles(files []LogFile) string {
	var b strings.Builder
	for _, f := range files {
		b.WriteString("==> ")
		b.WriteString(f.Name)
		b.WriteString(" <==\n")
		b.WriteString(f.Content)
		if !strings.HasSuffix(f.Content, "\n") {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func buildRunLogs(runID int64, jobID int64, source string, text string, note string) WorkflowLogs {
	text = cleanLogText(text)
	text, truncated := TailText(text, MaxLogBytes)
	return WorkflowLogs{
		RunID:     runID,
		JobID:     jobID,
		Source:    source,
		Text:      text,
		Truncated: truncated,
		Note:      note,
	}
}

// GetWorkflowRunLogs returns logs without approval. When job_id is zero it
// prefers logs from failed jobs, then falls back to the run-wide archive.
func GetWorkflowRunLogs(ctx context.Context, p Provider, repo string, runID, jobID int64) (WorkflowLogs, error) {
	if jobID > 0 {
		text, err := p.GetJobLogs(ctx, repo, jobID)
		if err != nil {
			return WorkflowLogs{}, err
		}
		return buildRunLogs(runID, jobID, "job", text, ""), nil
	}
	jobs, err := p.ListWorkflowRunJobs(ctx, repo, runID, ListOptions{Limit: MaxPageSize})
	if err == nil {
		var failed []WorkflowJob
		for _, j := range jobs {
			if isFailureConclusion(j.Conclusion) {
				failed = append(failed, j)
			}
		}
		if len(failed) > 0 {
			if len(failed) > 5 {
				failed = failed[:5]
			}
			var b strings.Builder
			included := 0
			for _, j := range failed {
				text, logErr := p.GetJobLogs(ctx, repo, j.ID)
				if logErr != nil {
					continue
				}
				included++
				b.WriteString("==> " + j.Name + " <==\n")
				b.WriteString(cleanLogText(text))
				if !strings.HasSuffix(text, "\n") {
					b.WriteString("\n")
				}
			}
			if included > 0 {
				note := ""
				if total := countFailures(jobs); included < total {
					note = fmt.Sprintf("only %d of %d failed jobs are included", included, total)
				}
				return buildRunLogs(runID, 0, "failed_jobs", b.String(), note), nil
			}
		}
	}
	if err := p.CheckRepo(repo); err != nil {
		return WorkflowLogs{}, err
	}
	files, err := p.GetRunLogs(ctx, repo, runID)
	if err != nil {
		return WorkflowLogs{}, err
	}
	return buildRunLogs(runID, 0, "run_archive", formatLogFiles(files), ""), nil
}

func isFailureConclusion(c string) bool {
	switch strings.ToLower(c) {
	case "failure", "timed_out", "cancelled", "startup_failure", "action_required":
		return true
	default:
		return false
	}
}

func countFailures(jobs []WorkflowJob) int {
	n := 0
	for _, j := range jobs {
		if isFailureConclusion(j.Conclusion) {
			n++
		}
	}
	return n
}
