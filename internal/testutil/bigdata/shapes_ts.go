package bigdata

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/timeseries"
)

// telemetryDevices is how many devices report. The number does not follow
// the size: more records mean shorter intervals, as a fleet that logs more
// often, so that a summary by day always has 100 series times 365 days.
const telemetryDevices = 100

// telemetrySpan is the time the readings are spread over.
const telemetrySpan = 365 * 24 * time.Hour

// telemetryTimeOf is the time of reading i: devices report in turn, once per
// round, and the rounds follow each other evenly over the year. Some readings
// arrive late (their time is before that of readings already stored), as in
// the readings shape.
func telemetryTimeOf(i, n int64, nd int64, r *splitmix) time.Time {
	d, round := i%nd, i/nd
	rounds := max(n/nd, 1)
	roundMs := float64(telemetrySpan.Milliseconds()) / float64(rounds)
	ms := int64(float64(round)*roundMs + float64(d)*roundMs/float64(nd))
	t := epoch.Add(time.Duration(ms) * time.Millisecond)
	switch x := r.float(); {
	case x < 0.002:
		t = t.Add(-time.Duration(1+r.intn(3*24*60)) * time.Minute)
	case x < 0.03:
		t = t.Add(-time.Duration(1+r.intn(6*60)) * time.Minute)
	}
	if t.Before(epoch) {
		t = epoch
	}
	return t
}

// telemetryID is the id of reading i: a UUIDv7 of its time, the bits after
// the time from the seed (contracts section 2).
func telemetryID(seed int64, i, n, nd int64) uuid.UUID {
	r := newRand(seed, saltTelemetry, i)
	t := telemetryTimeOf(i, n, nd, &r)
	r2 := newRand(seed, saltID^saltTelemetry<<8, i)
	var rnd [10]byte
	a, b := r2.next(), r2.next()
	for k := 0; k < 8; k++ {
		rnd[k] = byte(a >> (8 * k))
	}
	rnd[8], rnd[9] = byte(b), byte(b>>8)
	return timeseries.IDFor(t, rnd)
}

func (e *env) buildTelemetry(ctx context.Context, m *Manifest) error {
	seed := e.opt.Seed
	n := e.opt.Records
	nd := int64(min(telemetryDevices, max(2, n/10)))

	if _, err := e.newBase(ctx, "Devices"); err != nil {
		return err
	}
	dev, err := e.firstTable(ctx)
	if err != nil {
		return err
	}
	if err := e.reshape(ctx, dev, "Status", "", selectNames("Online", "Offline", "Maintenance")); err != nil {
		return err
	}
	if err := e.addField(ctx, dev, "Location", fieldtypes.Text, ""); err != nil {
		return err
	}
	if err := e.addField(ctx, dev, "Model", fieldtypes.Text, ""); err != nil {
		return err
	}
	width := e.opt.PartitionWidth
	if width == "" {
		width = "month"
	}
	created, err := e.a.Tables.CreateWithStorage(ctx, e.acc.Actor, e.baseID, "Telemetry", &api.NewTableStorage{
		Kind: "time_series", TimeFieldName: "Time", PartitionWidth: width,
		SeriesFields: []api.NewSeriesField{{Name: "Device", Type: "reference", Options: map[string]any{"tableId": dev.ID.String()}}},
	})
	if err != nil {
		return fmt.Errorf("create the time series: %w", err)
	}
	ts, err := e.a.Tables.Load(ctx, created.ID)
	if err != nil {
		return err
	}
	if err := e.reshape(ctx, ts, "Value", "Temperature", `{"format":"decimal","precision":1}`); err != nil {
		return err
	}
	for _, name := range []string{"Humidity", "Pressure"} {
		if err := e.addField(ctx, ts, name, fieldtypes.Number, `{"format":"decimal","precision":1}`); err != nil {
			return err
		}
	}
	if err := e.addField(ctx, ts, "Status", fieldtypes.SingleSelect, selectNames("ok", "warn", "error")); err != nil {
		return err
	}
	dev, df, err := e.reload(ctx, dev)
	if err != nil {
		return err
	}
	ts, tf, err := e.reload(ctx, ts)
	if err != nil {
		return err
	}

	devStatus := df["Status"].selectOptions()
	models := []string{"TH-100", "TH-200", "TH-300", "BX-7", "BX-9"}
	devJob := &tableJob{
		table: dev, fields: df, salt: saltDevices, n: nd,
		cols: []string{"Name", "Status", "Location", "Model"},
		row: func(b []byte, i int64) []byte {
			r := newRand(seed, saltDevices, i)
			b = append(b, "dev-"...)
			b = appendPadded(b, i+1, 5)
			b = append(b, '\t')
			b = append(b, devStatus[pickWeighted(&r, []float64{92, 5, 3})]...)
			b = append(b, '\t')
			b = appendText(b, cities[r.zipf(len(cities))])
			b = append(b, '\t')
			b = append(b, models[r.intn(len(models))]...)
			return b
		},
	}

	// The partitions the readings need: the parent has only the ones around
	// today.
	if err := e.a.TimeSeries.Ensure(ctx, ts, epoch.Add(-time.Hour), epoch.Add(telemetrySpan+time.Hour)); err != nil {
		return fmt.Errorf("make the partitions: %w", err)
	}

	status := tf["Status"].selectOptions()
	tsJob := &tableJob{
		table: ts, fields: tf, salt: saltTelemetry, n: n,
		cols: []string{"Time", "Device", "Temperature", "Humidity", "Pressure", "Status"},
		id: func(b []byte, i int64) []byte {
			return append(b, telemetryID(seed, i, n, nd).String()...)
		},
		created: func(i int64) time.Time {
			r := newRand(seed, saltTelemetry, i)
			return telemetryTimeOf(i, n, nd, &r)
		},
		row: func(b []byte, i int64) []byte {
			r := newRand(seed, saltTelemetry, i)
			t := telemetryTimeOf(i, n, nd, &r)
			d := i % nd
			b = appendTimestamp(b, t)
			b = append(b, '\t')
			b = appendID(b, seed, saltDevices, d)
			day := 2 * math.Pi * float64(t.Sub(epoch)/time.Minute) / 1440
			b = append(b, '\t')
			b = appendDecimal(b, 15+8*math.Sin(day)+float64(d%10-5)*0.6+0.3*r.normal(), 1)
			b = append(b, '\t')
			b = appendDecimal(b, math.Min(100, math.Max(0, 55+20*math.Cos(day)+2*r.normal())), 1)
			b = append(b, '\t')
			b = appendDecimal(b, 1013+8*math.Sin(day/5000)+0.8*r.normal(), 1)
			b = append(b, '\t')
			b = append(b, status[pickWeighted(&r, []float64{95.5, 4, 0.5})]...)
			return b
		},
	}
	if err := e.run(ctx, m, []*tableJob{devJob, tsJob}); err != nil {
		return err
	}

	m.Main = "Telemetry"
	plan := &m.Plan
	mid := n / 2
	plan.MidID = telemetryID(seed, mid, n, nd).String()
	plan.ByID = telemetryID(seed, n/3, n, nd).String()
	// A sort on the time field orders by the id: its cursor key is null.
	cursor, err := encodeCursor(telemetryID(seed, mid, n, nd).String(), json.RawMessage("null"))
	if err != nil {
		return err
	}
	plan.Sorts = []SortPlan{
		{Name: "time asc", FieldID: tf["Time"].ID.String(), Direction: api.Ascending, Cursor: cursor},
		// No deep page: a sort by a field without an index reads the table to
		// find its middle; the first page measures that.
		{Name: "temperature desc", FieldID: tf["Temperature"].ID.String(), Direction: api.Descending},
	}
	day := epoch.Add(telemetrySpan / 2).Truncate(24 * time.Hour)
	plan.Filters = []FilterPlan{
		{Name: "status is error", Selectivity: "0.5%", Filter: api.Filter{Operator: "eq", FieldID: fid(tf["Status"]), Value: status[2]}},
		{Name: "temperature over 25", Selectivity: "7%", Filter: api.Filter{Operator: "gt", FieldID: fid(tf["Temperature"]), Value: 25}},
	}
	plan.GroupFields = []string{tf["Status"].ID.String()}
	plan.SummaryFields = []string{tf["Temperature"].ID.String()}
	plan.Summary = []api.ColumnSummary{{FieldID: tf["Temperature"].ID, Operator: "average"}}
	plan.Insert = map[string]any{
		tf["Time"].ID.String(): "2026-01-15T10:00:00Z", tf["Device"].ID.String(): idString(seed, saltDevices, 0),
		tf["Temperature"].ID.String(): 21.5, tf["Humidity"].ID.String(): 48.0, tf["Pressure"].ID.String(): 1012.0, tf["Status"].ID.String(): status[0],
	}
	plan.Update = map[string]any{tf["Temperature"].ID.String(): 22.5, tf["Status"].ID.String(): status[1]}
	plan.TimeSeries = &TimeSeriesPlan{
		TableID: ts.ID.String(), BaseID: e.baseID.String(), Name: "Telemetry",
		TimeField: tf["Time"].ID.String(), DeviceField: tf["Device"].ID.String(), TempField: tf["Temperature"].ID.String(),
		HumidityField: tf["Humidity"].ID.String(), PressureField: tf["Pressure"].ID.String(), StatusField: tf["Status"].ID.String(),
		Start: epoch, End: epoch.Add(telemetrySpan), Devices: int(nd), Device: idString(seed, saltDevices, 7), Day: day,
		IngestStart: epoch.Add(telemetrySpan + 24*time.Hour), StatusOK: status[0], PartitionWidth: width,
	}
	return nil
}

// ------------------------------------------------------------------ events

func (e *env) buildEvents(ctx context.Context, m *Manifest) error {
	seed := e.opt.Seed
	n := e.opt.Records

	if _, err := e.newBase(ctx, "Events"); err != nil {
		return err
	}
	ev, err := e.firstTable(ctx)
	if err != nil {
		return err
	}
	if err := e.reshape(ctx, ev, "Status", "", selectNames("ok", "warn", "error")); err != nil {
		return err
	}
	if err := e.addField(ctx, ev, "Time", fieldtypes.DateTime, ""); err != nil {
		return err
	}
	if err := e.addField(ctx, ev, "Source", fieldtypes.Text, ""); err != nil {
		return err
	}
	if err := e.addField(ctx, ev, "Value", fieldtypes.Number, `{"format":"decimal","precision":1}`); err != nil {
		return err
	}
	ev, ef, err := e.reload(ctx, ev)
	if err != nil {
		return err
	}
	status := ef["Status"].selectOptions()
	timeOf := func(i int64, r *splitmix) time.Time {
		return epoch.Add(time.Duration(float64(i)/float64(n)*float64(telemetrySpan)) + time.Duration(r.intn(60))*time.Second)
	}
	job := &tableJob{
		table: ev, fields: ef, salt: saltEvents, n: n,
		cols: []string{"Name", "Status", "Time", "Source", "Value"},
		row: func(b []byte, i int64) []byte {
			r := newRand(seed, saltEvents, i)
			b = append(b, "EV-"...)
			b = appendPadded(b, i+1, 10)
			b = append(b, '\t')
			b = append(b, status[pickWeighted(&r, []float64{95.5, 4, 0.5})]...)
			b = append(b, '\t')
			b = appendTimestamp(b, timeOf(i, &r))
			b = append(b, '\t')
			b = append(b, "source-"...)
			b = appendPadded(b, int64(i%100), 3)
			b = append(b, '\t')
			b = appendDecimal(b, 20+10*r.normal(), 1)
			return b
		},
	}
	if err := e.run(ctx, m, []*tableJob{job}); err != nil {
		return err
	}
	m.Main = "Events"
	plan := &m.Plan
	plan.Sorts = []SortPlan{
		{Name: "name asc", FieldID: ef["Name"].ID.String(), Direction: api.Ascending},
	}
	plan.Filters = []FilterPlan{
		{Name: "status is error", Selectivity: "0.5%", Filter: api.Filter{Operator: "eq", FieldID: fid(ef["Status"]), Value: status[2]}},
		{Name: "value over 40", Selectivity: "2%", Filter: api.Filter{Operator: "gt", FieldID: fid(ef["Value"]), Value: 40}},
	}
	plan.Searches = []SearchPlan{{Name: "one event", Text: fmt.Sprintf("EV-%010d", n*7/10+1)}}
	plan.GroupFields = []string{ef["Status"].ID.String()}
	plan.SummaryFields = []string{ef["Value"].ID.String()}
	plan.Summary = []api.ColumnSummary{{FieldID: ef["Value"].ID, Operator: "average"}}
	plan.Insert = map[string]any{
		ef["Name"].ID.String(): "EV-NEW", ef["Status"].ID.String(): status[0], ef["Time"].ID.String(): "2026-01-15T10:00:00Z",
		ef["Source"].ID.String(): "source-001", ef["Value"].ID.String(): 21.5,
	}
	plan.Update = map[string]any{ef["Value"].ID.String(): 22.5, ef["Status"].ID.String(): status[1]}
	plan.ByID = idString(seed, saltEvents, n/3)
	plan.Convert = &ConvertPlan{TableID: ev.ID.String(), TimeField: ef["Time"].ID.String()}
	return e.addCursors(ctx, plan, job)
}
