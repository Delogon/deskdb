package transfer

// M7-D17: the corpus. Files that look like what people really import, with
// the suggestions the detectors must make for them and no others. Small files
// are in internal/detect/testdata; the logs of ten thousand rows and more are
// made here, deterministically, so that the repository holds no large file.

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/tables"
)

var corpusNow = time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)

type shape struct {
	timeSeries bool
	series     []string
	measures   []string
	hierarchy  string            // "parent>key" or ""
	personal   map[string]string // header -> kind
}

// lcg is a small deterministic random source.
type lcg uint64

func (l *lcg) next() float64 {
	*l = *l*6364136223846793005 + 1442695040888963407
	return float64(uint64(*l)>>11) / float64(1<<53)
}

func sensorLog(rows, devices int, german bool) string {
	var sb strings.Builder
	sep, tsFmt, head := ",", "2006-01-02 15:04:05", "Timestamp,Device,Temperature,Humidity,Status\n"
	if german {
		sep, tsFmt, head = ";", "02.01.2006 15:04:05", "Zeitstempel;Gerät;Temperatur;Feuchte;Status\n"
	}
	sb.WriteString(head)
	r := lcg(7)
	start := time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)
	for i := range rows {
		at := start.Add(time.Duration(i/devices)*5*time.Minute + time.Duration(i%devices)*time.Second)
		temp := fmt.Sprintf("%.1f", 18+4*math.Sin(float64(i)/300)+r.next())
		if german {
			temp = strings.Replace(temp, ".", ",", 1)
		}
		status := "ok"
		if r.next() < 0.02 {
			status = "warn"
		}
		fmt.Fprintf(&sb, "%s%sdev-%02d%s%s%s%d%s%s\n", at.Format(tsFmt), sep, i%devices, sep, temp, sep, 40+int(r.next()*20), sep, status)
	}
	return sb.String()
}

func orderLog(rows int) string {
	var sb strings.Builder
	sb.WriteString("Order,Placed,Customer,Total,Items\n")
	r := lcg(11)
	at := time.Date(2025, 1, 1, 8, 0, 0, 0, time.UTC)
	for i := range rows {
		at = at.Add(time.Duration(-math.Log(1-r.next())*600) * time.Second)
		fmt.Fprintf(&sb, "%d,%s,Customer %d,%.2f,%d\n", 10000+i, at.Format("2006-01-02 15:04:05"), int(r.next()*4000), 10+r.next()*500, 1+int(r.next()*9))
	}
	return sb.String()
}

// eventLog has a time, a level and a number, like a log, but the events come
// when they come.
func eventLog(rows int) string {
	var sb strings.Builder
	sb.WriteString("Time,Level,Duration ms\n")
	r := lcg(5)
	at := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	levels := []string{"info", "info", "info", "warn", "error"}
	for range rows {
		at = at.Add(time.Duration(-math.Log(1-r.next())*30) * time.Second)
		fmt.Fprintf(&sb, "%s,%s,%d\n", at.Format("2006-01-02 15:04:05"), levels[int(r.next()*5)], int(r.next()*900))
	}
	return sb.String()
}

func orderLogWithNotes(rows int) string {
	lines := strings.Split(sensorLog(rows, 20, false), "\n")
	lines[0] += ",Note"
	for i := 1; i < len(lines)-1; i++ {
		lines[i] += fmt.Sprintf(",checked by technician %d", i)
	}
	return strings.Join(lines, "\n")
}

func analyse(t *testing.T, name, text string) (api.ImportPreview, *detect.TimeSeries, *detect.Hierarchy, ParsedSource) {
	t.Helper()
	src, err := parseSource([]byte(text), ParseOptions{Filename: name})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	cols := buildPreviewColumns(src, tables.Table{}, func(tables.Field) bool { return false })
	dc := detectColumns(src, cols)
	rows := len(src.Rows)
	return api.ImportPreview{Columns: cols}, detect.TimeSeriesOf(rows, dc, corpusNow), detect.HierarchyOf(rows, dc), src
}

func TestCorpus(t *testing.T) {
	file := func(name string) string {
		b, err := os.ReadFile(filepath.Join("..", "detect", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	cases := []struct {
		name string
		text string
		want shape
	}{
		{"contacts.csv", file("contacts.csv"), shape{personal: map[string]string{
			"First name": "name", "Last name": "name", "Email": "email", "Phone": "phone", "Street": "address"}}},
		{"kontakte.csv", file("kontakte.csv"), shape{personal: map[string]string{
			"Vorname": "name", "Nachname": "name", "E-Mail": "email", "Telefon": "phone", "Geburtsdatum": "birthdate",
			"Straße": "address", "PLZ": "address"}}},
		{"inventory.csv", file("inventory.csv"), shape{}},
		{"tickets.csv", file("tickets.csv"), shape{}},
		{"orders_small.csv", file("orders_small.csv"), shape{}},
		{"bank_statement.csv", file("bank_statement.csv"), shape{personal: map[string]string{"Counterparty IBAN": "iban"}}},
		{"org_chart.csv", file("org_chart.csv"), shape{hierarchy: "Manager ID>Employee ID"}},
		{"abteilungen.csv", file("abteilungen.csv"), shape{hierarchy: "Übergeordnet>Nummer"}},
		{"sensor_log.csv", sensorLog(10_200, 24, false), shape{timeSeries: true, series: []string{"Device"}, measures: []string{"Temperature", "Humidity"}}},
		{"sensor_log_de.csv", sensorLog(10_200, 24, true), shape{timeSeries: true, series: []string{"Gerät"}, measures: []string{"Temperatur", "Feuchte"}}},
		{"sensor_log_short.csv", sensorLog(9_000, 24, false), shape{}},
		{"orders_big.csv", orderLog(12_000), shape{}},
		{"event_log.csv", eventLog(12_000), shape{}},
		{"sensor_log_notes.csv", orderLogWithNotes(10_200), shape{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pre, ts, h, src := analyse(t, c.name, c.text)
			if (ts != nil) != c.want.timeSeries {
				t.Fatalf("time series proposed: %v, want %v (%+v)", ts != nil, c.want.timeSeries, ts)
			}
			if ts != nil {
				var series, measures []string
				for _, i := range ts.SeriesColumns {
					series = append(series, src.Headers[i])
				}
				for _, i := range ts.MeasureColumns {
					measures = append(measures, src.Headers[i])
				}
				if !slices.Equal(series, c.want.series) || !slices.Equal(measures, c.want.measures) || src.Headers[ts.TimeColumn] == "" {
					t.Fatalf("series %v measures %v, want %v %v", series, measures, c.want.series, c.want.measures)
				}
				if len(ts.Reasons) == 0 || ts.IntervalSeconds != 300 {
					t.Fatalf("reasons %v interval %v", ts.Reasons, ts.IntervalSeconds)
				}
				if ts.Series != 24 && ts.Series != 0 {
					t.Fatalf("%d series, want 24", ts.Series)
				}
			}
			got := ""
			if h != nil {
				got = src.Headers[h.ParentColumn] + ">" + src.Headers[h.KeyColumn]
				if h.Loop {
					t.Fatalf("a loop in the corpus: %+v", h)
				}
			}
			if got != c.want.hierarchy {
				t.Fatalf("hierarchy %q, want %q", got, c.want.hierarchy)
			}
			gotPersonal := map[string]string{}
			for _, col := range pre.Columns {
				if col.SuggestedPersonal != "" {
					gotPersonal[col.Header] = col.SuggestedPersonal
				}
			}
			if c.want.personal == nil {
				c.want.personal = map[string]string{}
			}
			if !mapsEqual(gotPersonal, c.want.personal) {
				t.Fatalf("personal %v, want %v", gotPersonal, c.want.personal)
			}
			// A suggestion never carries a cell value.
			raw, _ := json.Marshal([]any{ts, h})
			for _, row := range src.Rows[:min(len(src.Rows), 50)] {
				for _, cell := range row {
					if len(cell) >= 4 && strings.Contains(string(raw), cell) {
						t.Fatalf("a suggestion contains the cell value %q: %s", cell, raw)
					}
				}
			}
		})
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
