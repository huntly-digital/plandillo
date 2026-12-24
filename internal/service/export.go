package service

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"plandillo/internal/store"
)

// WriteExport streams one consistent snapshot; even exports made before HTML quotas fit in memory one row at a time.
func (s *Service) WriteExport(ctx context.Context, projectID int64, f store.ExportFilter, dst io.Writer, start func(string)) error {
	if err := checkExportFilter(f); err != nil {
		return err
	}
	return s.read(ctx, func(tx *store.Tx) error {
		if projectID != 0 {
			if _, err := tx.GetProject(projectID); err != nil {
				return err
			}
		}
		stamp := nowTS()
		start(stamp)
		w := bufio.NewWriter(dst)
		enc := json.NewEncoder(w)
		if _, err := fmt.Fprintf(w, `{"exported_at":%q`, stamp); err != nil {
			return err
		}
		for _, section := range []string{"projects", "statuses", "labels", "fields", "views", "tasks", "notes", "pages", "activity", "html_documents"} {
			if _, err := fmt.Fprintf(w, `,%q:[`, section); err != nil {
				return err
			}
			first := true
			err := tx.ExportRows(section, projectID, f, func(row any) error {
				if !first {
					if err := w.WriteByte(','); err != nil {
						return err
					}
				}
				first = false
				return enc.Encode(row)
			})
			if err != nil {
				return err
			}
			if err := w.WriteByte(']'); err != nil {
				return err
			}
		}
		if err := w.WriteByte('}'); err != nil {
			return err
		}
		return w.Flush()
	})
}

func checkExportFilter(f store.ExportFilter) error {
	if f.From == "" && f.To == "" {
		if f.Date != "" {
			return invalid("date needs from or to")
		}
	} else if f.Date != "created" && f.Date != "done" {
		return invalid("date must be created or done when from or to is set")
	}
	for _, d := range []string{f.From, f.To} {
		if _, err := time.Parse(time.DateOnly, d); d != "" && err != nil {
			return invalid("from and to must be dates in YYYY-MM-DD form, got %q", d)
		}
	}
	if f.From != "" && f.To != "" && f.From > f.To {
		return invalid("from %s is after to %s", f.From, f.To)
	}
	for _, k := range f.Statuses {
		if k == "" {
			return invalid("status keys must not be empty")
		}
	}
	return nil
}
