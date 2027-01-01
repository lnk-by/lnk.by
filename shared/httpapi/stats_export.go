package httpapi

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service/stats"
)

// utf8BOM lets Excel open the CSV as UTF-8 (Hebrew, Russian, … link targets and campaign names).
const utf8BOM = "\uFEFF"

// statsExport streams a scope's statistics as granular rows: GET /stats/export?format=csv&table=daily
// (one table), format=json (every table the plan allows, or ?table=one) or format=zip (a CSV per table).
// Scope, range and time zone as /stats/summary; the plan's statsLevel decides which tables are allowed.
func statsExport(c *gin.Context, org *uuid.UUID) {
	q, level, ok := statsQuery(c, org)
	if !ok || !statsFilters(c, &q.Scope, level, q.CityStats) {
		return
	}
	historyFrom := stats.ClampHistory(&q)
	format := c.DefaultQuery("format", "csv")
	table := c.Query("table")

	var tables []string
	switch {
	case table != "" && table != "all":
		need, known := stats.TableLevel(table)
		if !known {
			abort(c, http.StatusBadRequest, "table must be one of links, daily, hourly, breakdowns or all")
			return
		}
		if need > level {
			abort(c, http.StatusForbidden, "your plan's statistics do not include the "+table+" table")
			return
		}
		tables = []string{table}
	case format == "csv":
		abort(c, http.StatusBadRequest, "format=csv needs one table (links, daily, hourly or breakdowns)")
		return
	default:
		for _, t := range stats.ExportTables {
			if need, _ := stats.TableLevel(t); need <= level {
				tables = append(tables, t)
			}
		}
	}
	if len(tables) == 0 {
		abort(c, http.StatusForbidden, "your plan does not include statistics")
		return
	}

	name := fmt.Sprintf("lnkby-stats_%s_%s", q.From.Format(time.DateOnly), q.To.Format(time.DateOnly))
	ctx := c.Request.Context()
	w := bufio.NewWriterSize(c.Writer, 64<<10)
	var err error
	switch format {
	case "csv":
		attachment(c, "text/csv; charset=utf-8", fmt.Sprintf("%s_%s.csv", name, tables[0]))
		_, _ = w.WriteString(utf8BOM)
		err = writeCSV(ctx, w, q, tables[0], level)
	case "zip":
		attachment(c, "application/zip", name+".zip")
		zw := zip.NewWriter(w)
		for _, t := range tables {
			var f io.Writer
			if f, err = zw.Create(t + ".csv"); err != nil {
				break
			}
			_, _ = io.WriteString(f, utf8BOM)
			if err = writeCSV(ctx, f, q, t, level); err != nil {
				break
			}
		}
		if cerr := zw.Close(); err == nil {
			err = cerr
		}
	case "json":
		attachment(c, "application/json; charset=utf-8", name+".json")
		err = writeJSON(ctx, w, q, tables, level, historyFrom)
	default:
		abort(c, http.StatusBadRequest, "format must be csv, json or zip")
		return
	}
	if ferr := w.Flush(); err == nil {
		err = ferr
	}
	if err != nil {
		// The status line is already sent; the client sees a truncated file. Log for the operator.
		log.Printf("stats export (%s %v): %v", format, tables, err)
		_ = c.Error(err)
	}
}

func attachment(c *gin.Context, contentType, filename string) {
	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", `attachment; filename="`+filename+`"`)
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusOK)
}

func writeCSV(ctx context.Context, w io.Writer, q stats.SummaryQuery, table string, level int) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(stats.Columns(table, level, q.QRStats)); err != nil {
		return err
	}
	rec := make([]string, 0, 8)
	err := stats.ExportTable(ctx, q, table, level, func(row []any) error {
		rec = rec[:0]
		for _, v := range row {
			rec = append(rec, cell(v))
		}
		return cw.Write(rec)
	})
	cw.Flush()
	if err != nil {
		return err
	}
	return cw.Error()
}

func cell(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int:
		return strconv.Itoa(x)
	case time.Time:
		return x.Format(time.RFC3339)
	}
	return fmt.Sprint(v)
}

// writeJSON writes {"from","to","tz",["historyFrom",]"<table>":[{column: value}, …], …}, row by row.
func writeJSON(ctx context.Context, w io.Writer, q stats.SummaryQuery, tables []string, level int, historyFrom string) error {
	head := map[string]string{"from": q.From.Format(time.DateOnly), "to": q.To.Format(time.DateOnly), "tz": q.Loc.String()}
	if historyFrom != "" {
		head["historyFrom"] = historyFrom
	}
	b, _ := json.Marshal(head)
	if _, err := w.Write(b[:len(b)-1]); err != nil { // without the closing brace
		return err
	}
	for _, t := range tables {
		cols := stats.Columns(t, level, q.QRStats)
		if _, err := fmt.Fprintf(w, ",%q:[", t); err != nil {
			return err
		}
		first := true
		err := stats.ExportTable(ctx, q, t, level, func(row []any) error {
			obj := make(map[string]any, len(cols))
			for i, col := range cols {
				obj[col] = row[i]
			}
			line, err := json.Marshal(obj)
			if err != nil {
				return err
			}
			if !first {
				if _, err := io.WriteString(w, ","); err != nil {
					return err
				}
			}
			first = false
			_, err = w.Write(line)
			return err
		})
		if err != nil {
			return err
		}
		if _, err := io.WriteString(w, "]"); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, "}\n")
	return err
}
