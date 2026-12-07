package bigdata

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
)

// pickWeighted returns an index by the weights (they need not add up to 1).
func pickWeighted(r *splitmix, weights []float64) int {
	total := 0.0
	for _, w := range weights {
		total += w
	}
	x := r.float() * total
	for i, w := range weights {
		if x < w {
			return i
		}
		x -= w
	}
	return len(weights) - 1
}

func appendBool(b []byte, v bool) []byte {
	if v {
		return append(b, 't')
	}
	return append(b, 'f')
}

// edgeLine appends one line of the links table.
func edgeLine(b []byte, field string, seed int64, srcSalt uint64, src int64, tgtSalt uint64, tgt int64, ordinal int) []byte {
	b = append(b, field...)
	b = append(b, '\t')
	b = appendID(b, seed, srcSalt, src)
	b = append(b, '\t')
	b = appendID(b, seed, tgtSalt, tgt)
	b = append(b, '\t')
	b = appendPadded(b, int64(ordinal), 1)
	return append(b, '\n')
}

func fid(f fieldRef) *uuid.UUID { id := f.ID; return &id }

// ------------------------------------------------------------------ orders

func (e *env) buildOrders(ctx context.Context, m *Manifest) error {
	seed := e.opt.Seed
	n := e.opt.Records
	nc := max(10, n/10)

	if _, err := e.newBase(ctx, "Customers"); err != nil {
		return err
	}
	cust, err := e.firstTable(ctx)
	if err != nil {
		return err
	}
	if err := e.reshape(ctx, cust, "Status", "Segment", selectNames("Active", "Dormant", "Closed")); err != nil {
		return err
	}
	if err := e.addField(ctx, cust, "City", fieldtypes.Text, ""); err != nil {
		return err
	}
	if err := e.addField(ctx, cust, "Email", fieldtypes.Email, ""); err != nil {
		return err
	}
	ord, err := e.newTable(ctx, "Orders")
	if err != nil {
		return err
	}
	if err := e.reshape(ctx, ord, "Status", "", selectNames("New", "Paid", "Shipped", "Delivered", "Returned")); err != nil {
		return err
	}
	if err := e.addField(ctx, ord, "Customer", fieldtypes.Link, fmt.Sprintf(`{"targetTableId":%q,"relation":"manyToMany"}`, cust.ID)); err != nil {
		return err
	}
	if err := e.addField(ctx, ord, "Amount", fieldtypes.Number, `{"format":"decimal","precision":2}`); err != nil {
		return err
	}
	if err := e.addField(ctx, ord, "Quantity", fieldtypes.Number, `{"format":"integer"}`); err != nil {
		return err
	}
	if err := e.addField(ctx, ord, "Category", fieldtypes.SingleSelect, selectNames("Hardware", "Software", "Office", "Furniture", "Services", "Travel", "Training", "Other")); err != nil {
		return err
	}
	if err := e.addField(ctx, ord, "Ordered", fieldtypes.Date, ""); err != nil {
		return err
	}
	if err := e.addField(ctx, ord, "Express", fieldtypes.Checkbox, ""); err != nil {
		return err
	}
	if err := e.addField(ctx, ord, "Delivered", fieldtypes.DateTime, ""); err != nil {
		return err
	}
	cust, cf, err := e.reload(ctx, cust)
	if err != nil {
		return err
	}
	ord, of, err := e.reload(ctx, ord)
	if err != nil {
		return err
	}

	segments := cf["Segment"].selectOptions()
	custJob := &tableJob{
		table: cust, fields: cf, salt: saltCustomers, n: nc,
		cols: []string{"Name", "Segment", "City", "Email"},
		row: func(b []byte, i int64) []byte {
			r := newRand(seed, saltCustomers, i)
			first, last := firstNames[r.intn(len(firstNames))], lastNames[r.intn(len(lastNames))]
			b = appendText(b, first+" "+last)
			b = append(b, '\t')
			b = append(b, segments[pickWeighted(&r, []float64{80, 15, 5})]...)
			b = append(b, '\t')
			b = appendText(b, cities[r.zipf(len(cities))])
			b = append(b, '\t')
			b = appendText(b, fmt.Sprintf("%s.%s.%d@example.org", asciiFold(first), asciiFold(last), i))
			return b
		},
	}

	statuses := of["Status"].selectOptions()
	categories := of["Category"].selectOptions()
	custField := of["Customer"].ID.String()
	ordJob := &tableJob{
		table: ord, fields: of, salt: saltOrders, n: n,
		cols: []string{"Name", "Notes", "Status", "Amount", "Quantity", "Category", "Ordered", "Express", "Delivered"},
		row: func(b []byte, i int64) []byte {
			r := newRand(seed, saltOrders, i)
			b = append(b, "ORD-"...)
			b = appendPadded(b, i+1, 9)
			b = append(b, '\t')
			if r.chance(0.3) {
				b = appendParagraph(b, &r, wordsEN, 4+r.intn(9))
			} else {
				b = append(b, null...)
			}
			b = append(b, '\t')
			status := pickWeighted(&r, []float64{10, 25, 25, 35, 5})
			b = append(b, statuses[status]...)
			b = append(b, '\t')
			amount := math.Min(math.Max(math.Exp(4+r.normal()), 0.5), 100000)
			b = appendDecimal(b, amount, 2)
			b = append(b, '\t')
			b = appendPadded(b, int64(1+r.zipf(20)), 1)
			b = append(b, '\t')
			b = append(b, categories[r.zipf(len(categories))]...)
			b = append(b, '\t')
			day := time.Duration(float64(i)/float64(n)*730*24) * time.Hour
			ordered := epoch.Add(day + time.Duration(r.intn(7)-3)*24*time.Hour)
			b = appendDate(b, ordered)
			b = append(b, '\t')
			b = appendBool(b, r.chance(0.1))
			b = append(b, '\t')
			if status >= 2 && r.chance(0.85) {
				b = appendTimestamp(b, ordered.Add(time.Duration(24+r.intn(14*24*3600/60))*time.Hour/24+time.Duration(r.intn(86400))*time.Second))
			} else {
				b = append(b, null...)
			}
			return b
		},
		links: []linkJob{{
			field: of["Customer"].ID,
			edges: func(b []byte, i int64) ([]byte, int) {
				r := newRand(seed, saltOrders^0x11, i)
				return edgeLine(b, custField, seed, saltOrders, i, saltCustomers, int64(r.zipf(int(nc))), 0), 1
			},
		}},
	}
	if err := e.run(ctx, m, []*tableJob{custJob, ordJob}); err != nil {
		return err
	}

	m.Main = "Orders"
	rare := fmt.Sprintf("ORD-%09d", n*7/10+1)
	plan := &m.Plan
	plan.Sorts = []SortPlan{
		{Name: "name asc", FieldID: of["Name"].ID.String(), Direction: api.Ascending},
		{Name: "amount desc", FieldID: of["Amount"].ID.String(), Direction: api.Descending},
		{Name: "ordered asc", FieldID: of["Ordered"].ID.String(), Direction: api.Ascending},
	}
	plan.Filters = []FilterPlan{
		{Name: "status is Paid", Selectivity: "25%", Filter: api.Filter{Operator: "eq", FieldID: fid(of["Status"]), Value: statuses[1]}},
		{Name: "amount over 300", Selectivity: "5%", Filter: api.Filter{Operator: "gt", FieldID: fid(of["Amount"]), Value: 300}},
		{Name: "ordered in one month", Selectivity: "4%", Filter: api.Filter{Operator: "and", Args: []api.Filter{
			{Operator: "gte", FieldID: fid(of["Ordered"]), Value: "2025-06-01"},
			{Operator: "lt", FieldID: fid(of["Ordered"]), Value: "2025-07-01"},
		}}},
	}
	plan.Searches = []SearchPlan{{Name: "one order", Text: rare}, {Name: "common word", Text: "the"}}
	plan.GroupFields = []string{of["Status"].ID.String()}
	plan.SummaryFields = []string{of["Amount"].ID.String()}
	plan.Summary = []api.ColumnSummary{{FieldID: of["Amount"].ID, Operator: "sum"}}
	plan.Insert = map[string]any{
		of["Name"].ID.String(): "ORD-NEW", of["Status"].ID.String(): statuses[0], of["Amount"].ID.String(): 42.5,
		of["Quantity"].ID.String(): 3, of["Category"].ID.String(): categories[0], of["Ordered"].ID.String(): "2026-01-15",
		of["Customer"].ID.String(): []string{idString(seed, saltCustomers, 0)},
	}
	plan.Update = map[string]any{of["Status"].ID.String(): statuses[1], of["Amount"].ID.String(): 43.5}
	plan.ByID = idString(seed, saltOrders, n/3)
	return e.addCursors(ctx, plan, ordJob)
}

// asciiFold writes a name in lower case without umlauts, for addresses.
func asciiFold(s string) string {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			out = append(out, byte(r))
		case r >= 'A' && r <= 'Z':
			out = append(out, byte(r+32))
		case r == 'ä' || r == 'Ä':
			out = append(out, 'a', 'e')
		case r == 'ö' || r == 'Ö':
			out = append(out, 'o', 'e')
		case r == 'ü' || r == 'Ü':
			out = append(out, 'u', 'e')
		case r == 'ß':
			out = append(out, 's', 's')
		}
	}
	return string(out)
}

// addCursors makes the deep cursor of every planned sort, and one for the
// default order, which is by id.
func (e *env) addCursors(ctx context.Context, plan *Plan, j *tableJob) error {
	for i := range plan.Sorts {
		s := &plan.Sorts[i]
		var name string
		for n, f := range j.fields {
			if f.ID.String() == s.FieldID {
				name = n
			}
		}
		cursor, err := e.deepCursor(ctx, j, name, s.Direction == api.Ascending)
		if err != nil {
			return err
		}
		s.Cursor = cursor
	}
	return nil
}

// ---------------------------------------------------------------- readings

func (e *env) buildReadings(ctx context.Context, m *Manifest) error {
	seed := e.opt.Seed
	n := e.opt.Records
	nd := min(max(10, n/100), 2000)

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
	rd, err := e.newTable(ctx, "Readings")
	if err != nil {
		return err
	}
	if err := e.reshape(ctx, rd, "Status", "", selectNames("ok", "warn", "error")); err != nil {
		return err
	}
	if err := e.addField(ctx, rd, "Time", fieldtypes.DateTime, ""); err != nil {
		return err
	}
	if err := e.addField(ctx, rd, "Device", fieldtypes.Link, fmt.Sprintf(`{"targetTableId":%q,"relation":"manyToMany"}`, dev.ID)); err != nil {
		return err
	}
	for _, name := range []string{"Temperature", "Humidity", "Pressure"} {
		if err := e.addField(ctx, rd, name, fieldtypes.Number, `{"format":"decimal","precision":1}`); err != nil {
			return err
		}
	}
	dev, df, err := e.reload(ctx, dev)
	if err != nil {
		return err
	}
	rd, rf, err := e.reload(ctx, rd)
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

	status := rf["Status"].selectOptions()
	devField := rf["Device"].ID.String()
	deviceOf := func(i int64) int64 { return i % nd }
	// A device reports once a minute; the devices of one tick are spread over
	// the minute. Most rows arrive in time order. Some arrive late, some very
	// late (a device that was offline and sends its buffer): their time is
	// before that of rows already stored, which is what a time-series table
	// has to cope with.
	timeOf := func(i int64, r *splitmix) time.Time {
		d, tick := i%nd, i/nd
		t := epoch.Add(time.Duration(tick)*time.Minute + time.Duration(d)*time.Minute/time.Duration(nd))
		switch x := r.float(); {
		case x < 0.002:
			t = t.Add(-time.Duration(1+r.intn(3*24*60)) * time.Minute)
		case x < 0.03:
			t = t.Add(-time.Duration(1+r.intn(6*60)) * time.Minute)
		}
		return t
	}
	rdJob := &tableJob{
		table: rd, fields: rf, salt: saltReadings, n: n,
		cols: []string{"Name", "Status", "Time", "Temperature", "Humidity", "Pressure"},
		row: func(b []byte, i int64) []byte {
			r := newRand(seed, saltReadings, i)
			d, tick := deviceOf(i), float64(i/nd)
			b = append(b, "R-"...)
			b = appendPadded(b, i+1, 10)
			b = append(b, '\t')
			b = append(b, status[pickWeighted(&r, []float64{95.5, 4, 0.5})]...)
			b = append(b, '\t')
			b = appendTimestamp(b, timeOf(i, &r))
			day := 2 * math.Pi * tick / 1440
			b = append(b, '\t')
			b = appendDecimal(b, 15+8*math.Sin(day)+float64(d%10-5)*0.6+0.3*r.normal(), 1)
			b = append(b, '\t')
			b = appendDecimal(b, math.Min(100, math.Max(0, 55+20*math.Cos(day)+2*r.normal())), 1)
			b = append(b, '\t')
			b = appendDecimal(b, 1013+8*math.Sin(tick/5000)+0.8*r.normal(), 1)
			return b
		},
		links: []linkJob{{
			field: rf["Device"].ID,
			edges: func(b []byte, i int64) ([]byte, int) {
				return edgeLine(b, devField, seed, saltReadings, i, saltDevices, deviceOf(i), 0), 1
			},
		}},
	}
	if err := e.run(ctx, m, []*tableJob{devJob, rdJob}); err != nil {
		return err
	}

	m.Main = "Readings"
	plan := &m.Plan
	plan.Sorts = []SortPlan{
		{Name: "name asc", FieldID: rf["Name"].ID.String(), Direction: api.Ascending},
		{Name: "temperature desc", FieldID: rf["Temperature"].ID.String(), Direction: api.Descending},
		{Name: "time asc", FieldID: rf["Time"].ID.String(), Direction: api.Ascending},
	}
	day := epoch.Add(time.Duration(n/nd/2) * time.Minute)
	plan.Filters = []FilterPlan{
		{Name: "status is error", Selectivity: "0.5%", Filter: api.Filter{Operator: "eq", FieldID: fid(rf["Status"]), Value: status[2]}},
		{Name: "temperature over 25", Selectivity: "7%", Filter: api.Filter{Operator: "gt", FieldID: fid(rf["Temperature"]), Value: 25}},
		{Name: "time in one hour", Selectivity: "rows of one hour", Filter: api.Filter{Operator: "and", Args: []api.Filter{
			{Operator: "gte", FieldID: fid(rf["Time"]), Value: day.Format(time.RFC3339)},
			{Operator: "lt", FieldID: fid(rf["Time"]), Value: day.Add(time.Hour).Format(time.RFC3339)},
		}}},
	}
	plan.Searches = []SearchPlan{{Name: "one reading", Text: fmt.Sprintf("R-%010d", n*7/10+1)}, {Name: "common text", Text: "R-00"}}
	plan.GroupFields = []string{rf["Status"].ID.String()}
	plan.SummaryFields = []string{rf["Temperature"].ID.String()}
	plan.Summary = []api.ColumnSummary{{FieldID: rf["Temperature"].ID, Operator: "average"}}
	plan.Insert = map[string]any{
		rf["Name"].ID.String(): "R-NEW", rf["Status"].ID.String(): status[0], rf["Time"].ID.String(): "2026-01-15T10:00:00Z",
		rf["Temperature"].ID.String(): 21.5, rf["Humidity"].ID.String(): 48.0, rf["Pressure"].ID.String(): 1012.0,
		rf["Device"].ID.String(): []string{idString(seed, saltDevices, 0)},
	}
	plan.Update = map[string]any{rf["Temperature"].ID.String(): 22.5, rf["Status"].ID.String(): status[1]}
	plan.ByID = idString(seed, saltReadings, n/3)
	return e.addCursors(ctx, plan, rdJob)
}

// ------------------------------------------------------------ organisation

func (e *env) buildOrganisation(ctx context.Context, m *Manifest) error {
	seed := e.opt.Seed
	n := e.opt.Records

	if _, err := e.newBase(ctx, "Units"); err != nil {
		return err
	}
	units, err := e.firstTable(ctx)
	if err != nil {
		return err
	}
	if err := e.reshape(ctx, units, "Status", "", selectNames("Active", "Planned", "Closed")); err != nil {
		return err
	}
	if err := e.addField(ctx, units, "Kind", fieldtypes.SingleSelect, selectNames("Company", "Division", "Department", "Team")); err != nil {
		return err
	}
	if err := e.addField(ctx, units, "Headcount", fieldtypes.Number, `{"format":"integer"}`); err != nil {
		return err
	}
	if err := e.addField(ctx, units, "Founded", fieldtypes.Date, ""); err != nil {
		return err
	}
	// A parent has many children and a child has one parent: one to many,
	// which the database enforces. The network is many to many.
	if err := e.addField(ctx, units, "Children", fieldtypes.Link, fmt.Sprintf(`{"targetTableId":%q,"relation":"oneToMany"}`, units.ID)); err != nil {
		return err
	}
	if err := e.addField(ctx, units, "Connections", fieldtypes.Link, fmt.Sprintf(`{"targetTableId":%q,"relation":"manyToMany"}`, units.ID)); err != nil {
		return err
	}
	units, uf, err := e.reload(ctx, units)
	if err != nil {
		return err
	}
	status := uf["Status"].selectOptions()
	kinds := uf["Kind"].selectOptions()
	childField, connField := uf["Children"].ID.String(), uf["Connections"].ID.String()

	// The parent of node i is a node with a smaller index, so the nodes form a
	// tree with the first as its root; its fan-out varies between 3 and 8.
	parentOf := func(i int64) int64 { return (i - 1) / (3 + i%6) }
	kindOf := func(i int64) int {
		switch {
		case i == 0:
			return 0
		case i < 10:
			return 1
		case i < max(n/100, 11):
			return 2
		}
		return 3
	}
	job := &tableJob{
		table: units, fields: uf, salt: saltNodes, n: n,
		cols: []string{"Name", "Status", "Kind", "Headcount", "Founded"},
		row: func(b []byte, i int64) []byte {
			r := newRand(seed, saltNodes, i)
			b = appendText(b, kindsEN[kindOf(i)]+" "+wordsEN[r.zipf(len(wordsEN))]+" ")
			b = appendPadded(b, i+1, 6)
			b = append(b, '\t')
			b = append(b, status[pickWeighted(&r, []float64{90, 7, 3})]...)
			b = append(b, '\t')
			b = append(b, kinds[kindOf(i)]...)
			b = append(b, '\t')
			b = appendPadded(b, int64(1+r.zipf(80)), 1)
			b = append(b, '\t')
			b = appendDate(b, epoch.Add(-time.Duration(r.intn(40*365))*24*time.Hour))
			return b
		},
		links: []linkJob{
			{field: uf["Children"].ID, edges: func(b []byte, i int64) ([]byte, int) {
				if i == 0 {
					return b, 0
				}
				return edgeLine(b, childField, seed, saltNodes, parentOf(i), saltNodes, i, int(i%64)), 1
			}},
			{field: uf["Connections"].ID, edges: func(b []byte, i int64) ([]byte, int) {
				r := newRand(seed, saltEdges, i)
				k := 3 + r.intn(5) // three to seven: five on average
				var seen [8]int64
				count := 0
				for count < k && n > int64(k)+1 {
					t := int64(r.zipf(int(n)))
					if r.chance(0.5) {
						t = i + int64(r.intn(2000)) - 1000 // neighbours: communities
					}
					if t < 0 || t >= n || t == i {
						continue
					}
					dup := false
					for _, s := range seen[:count] {
						dup = dup || s == t
					}
					if dup {
						continue
					}
					seen[count] = t
					b = edgeLine(b, connField, seed, saltNodes, i, saltNodes, t, count)
					count++
				}
				return b, count
			}},
		},
	}
	if err := e.run(ctx, m, []*tableJob{job}); err != nil {
		return err
	}

	m.Main = "Units"
	plan := &m.Plan
	plan.Sorts = []SortPlan{
		{Name: "name asc", FieldID: uf["Name"].ID.String(), Direction: api.Ascending},
		{Name: "headcount desc", FieldID: uf["Headcount"].ID.String(), Direction: api.Descending},
		{Name: "founded asc", FieldID: uf["Founded"].ID.String(), Direction: api.Ascending},
	}
	plan.Filters = []FilterPlan{
		{Name: "kind is Department", Selectivity: "1%", Filter: api.Filter{Operator: "eq", FieldID: fid(uf["Kind"]), Value: kinds[2]}},
		{Name: "headcount over 50", Selectivity: "6%", Filter: api.Filter{Operator: "gt", FieldID: fid(uf["Headcount"]), Value: 50}},
		{Name: "name contains Team report", Selectivity: "a few %", Filter: api.Filter{Operator: "contains", FieldID: fid(uf["Name"]), Value: "Team report"}},
	}
	plan.Searches = []SearchPlan{{Name: "one unit", Text: fmt.Sprintf(" %06d", n*7/10+1)}, {Name: "common word", Text: "the"}}
	plan.GroupFields = []string{uf["Kind"].ID.String()}
	plan.SummaryFields = []string{uf["Headcount"].ID.String()}
	plan.Summary = []api.ColumnSummary{{FieldID: uf["Headcount"].ID, Operator: "sum"}}
	plan.Insert = map[string]any{
		uf["Name"].ID.String(): "Team new", uf["Status"].ID.String(): status[0], uf["Kind"].ID.String(): kinds[3],
		uf["Headcount"].ID.String(): 12, uf["Founded"].ID.String(): "2026-01-15",
		uf["Connections"].ID.String(): []string{idString(seed, saltNodes, 1)},
	}
	plan.Update = map[string]any{uf["Headcount"].ID.String(): 13, uf["Status"].ID.String(): status[1]}
	plan.ByID = idString(seed, saltNodes, n/3)
	plan.Graph = &GraphPlan{
		TableID: units.ID.String(), Children: childField, Connection: connField,
		Root: idString(seed, saltNodes, 0), Mid: idString(seed, saltNodes, n/2), Leaf: idString(seed, saltNodes, n-1), Far: idString(seed, saltNodes, n*3/4),
	}
	return e.addCursors(ctx, plan, job)
}

var kindsEN = []string{"Company", "Division", "Department", "Team"}

// ---------------------------------------------------------------- articles

func (e *env) buildArticles(ctx context.Context, m *Manifest) error {
	seed := e.opt.Seed
	n := e.opt.Records

	if _, err := e.newBase(ctx, "Articles"); err != nil {
		return err
	}
	art, err := e.firstTable(ctx)
	if err != nil {
		return err
	}
	if err := e.reshape(ctx, art, "Notes", "Body", ""); err != nil {
		return err
	}
	if err := e.reshape(ctx, art, "Status", "Language", selectNames("English", "Deutsch")); err != nil {
		return err
	}
	if err := e.addField(ctx, art, "Author", fieldtypes.Text, ""); err != nil {
		return err
	}
	if err := e.addField(ctx, art, "Published", fieldtypes.Date, ""); err != nil {
		return err
	}
	if err := e.addField(ctx, art, "Words", fieldtypes.Number, `{"format":"integer"}`); err != nil {
		return err
	}
	if err := e.addField(ctx, art, "Topic", fieldtypes.SingleSelect, selectNames("Finance", "Law", "Health", "Energy", "Transport", "Education", "Culture", "Science", "Sport", "Politics", "Travel", "Food")); err != nil {
		return err
	}
	art, af, err := e.reload(ctx, art)
	if err != nil {
		return err
	}
	lang := af["Language"].selectOptions()
	topics := af["Topic"].selectOptions()
	authorOf := func(i int64) string {
		r := newRand(seed, saltArticles^0xa0, i)
		return firstNames[r.zipf(len(firstNames))] + " " + lastNames[r.intn(len(lastNames))]
	}
	// The body's length: most are a few hundred words, some a few thousand
	// (a TOASTed value, several kilobytes of text).
	words := func(r *splitmix) int {
		switch x := r.float(); {
		case x < 0.01:
			return 2500 + r.intn(1500)
		case x < 0.15:
			return 250 + r.intn(550)
		}
		return 60 + r.intn(190)
	}
	job := &tableJob{
		table: art, fields: af, salt: saltArticles, n: n,
		cols: []string{"Name", "Body", "Language", "Author", "Published", "Words", "Topic"},
		row: func(b []byte, i int64) []byte {
			r := newRand(seed, saltArticles, i)
			de := r.chance(0.5)
			vocab := wordsEN
			if de {
				vocab = wordsDE
			}
			b = appendWords(b, &r, vocab, 4+r.intn(6))
			b = append(b, '\t')
			w := words(&r)
			for left := w; left > 0; {
				p := min(left, 40+r.intn(80))
				b = appendParagraph(b, &r, vocab, p)
				left -= p
				if left > 0 {
					b = append(b, '\\', 'n', '\\', 'n')
				}
			}
			b = append(b, '\t')
			if de {
				b = append(b, lang[1]...)
			} else {
				b = append(b, lang[0]...)
			}
			b = append(b, '\t')
			b = appendText(b, authorOf(i))
			b = append(b, '\t')
			b = appendDate(b, epoch.Add(time.Duration(float64(i)/float64(n)*730*24)*time.Hour))
			b = append(b, '\t')
			b = appendPadded(b, int64(w), 1)
			b = append(b, '\t')
			b = append(b, topics[r.zipf(len(topics))]...)
			return b
		},
	}
	if err := e.run(ctx, m, []*tableJob{job}); err != nil {
		return err
	}

	m.Main = "Articles"
	plan := &m.Plan
	plan.Sorts = []SortPlan{
		{Name: "title asc", FieldID: af["Name"].ID.String(), Direction: api.Ascending},
		{Name: "words desc", FieldID: af["Words"].ID.String(), Direction: api.Descending},
		{Name: "published asc", FieldID: af["Published"].ID.String(), Direction: api.Ascending},
	}
	plan.Filters = []FilterPlan{
		{Name: "language is Deutsch", Selectivity: "50%", Filter: api.Filter{Operator: "eq", FieldID: fid(af["Language"]), Value: lang[1]}},
		{Name: "words over 1000", Selectivity: "1%", Filter: api.Filter{Operator: "gt", FieldID: fid(af["Words"]), Value: 1000}},
		{Name: "title contains Bericht", Selectivity: "a few %", Filter: api.Filter{Operator: "contains", FieldID: fid(af["Name"]), Value: "Bericht"}},
	}
	plan.Searches = []SearchPlan{{Name: "one author", Text: authorOf(n * 7 / 10)}, {Name: "common word", Text: "Qualität"}}
	plan.GroupFields = []string{af["Language"].ID.String()}
	plan.SummaryFields = []string{af["Words"].ID.String()}
	plan.Summary = []api.ColumnSummary{{FieldID: af["Words"].ID, Operator: "sum"}}
	plan.Insert = map[string]any{
		af["Name"].ID.String(): "A new article", af["Body"].ID.String(): "A short body text for the new article.",
		af["Language"].ID.String(): lang[0], af["Author"].ID.String(): "Scale Test", af["Published"].ID.String(): "2026-01-15",
		af["Words"].ID.String(): 8, af["Topic"].ID.String(): topics[0],
	}
	plan.Update = map[string]any{af["Words"].ID.String(): 9, af["Language"].ID.String(): lang[1]}
	plan.ByID = idString(seed, saltArticles, n/3)
	plan.Meaning = &MeaningPlan{TableID: art.ID.String(), Field: af["Body"].ID.String(), Query: "quality report about the budget and the delivery plan"}
	return e.addCursors(ctx, plan, job)
}
