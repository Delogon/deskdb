package bigdata

import (
	"math"
	"strconv"
	"time"
)

// Every value of a generated record is a pure function of the seed, the
// table and the record's index. Nothing is kept between records, so a table
// can be filled by any number of workers in any order and still comes out the
// same, and a record can be recomputed later (the link of an order to its
// customer, the id a test looks up).

// splitmix is the SplitMix64 generator: a few instructions per number, good
// enough for test data, and trivially seedable from a counter.
type splitmix struct{ state uint64 }

func newRand(seed int64, salt uint64, index int64) splitmix {
	r := splitmix{state: uint64(seed)*0x9E3779B97F4A7C15 ^ salt*0xD1B54A32D192ED03 ^ uint64(index)*0xA24BAED4963EE407}
	r.next() // one round so that neighbouring indexes do not start alike
	return r
}

func (r *splitmix) next() uint64 {
	r.state += 0x9E3779B97F4A7C15
	z := r.state
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}

// intn returns a number in [0, n).
func (r *splitmix) intn(n int) int {
	if n <= 1 {
		return 0
	}
	return int((r.next() >> 11) % uint64(n))
}

// float returns a number in [0, 1).
func (r *splitmix) float() float64 { return float64(r.next()>>11) / (1 << 53) }

// chance is true with probability p.
func (r *splitmix) chance(p float64) bool { return r.float() < p }

// normal returns a number from the standard normal distribution (the sum of
// twelve uniform numbers: cheap and close enough).
func (r *splitmix) normal() float64 {
	s := 0.0
	for range 12 {
		s += r.float()
	}
	return s - 6
}

// zipf picks an index in [0, n) with a heavy head, the way words and
// customers are distributed in real data.
func (r *splitmix) zipf(n int) int {
	f := r.float()
	return int(float64(n) * f * f * f)
}

// Salts keep the streams of different tables and columns apart.
const (
	saltID        = 0x1d
	saltOrders    = 0x0e
	saltCustomers = 0xc5
	saltReadings  = 0x7e
	saltDevices   = 0xde
	saltNodes     = 0x40
	saltEdges     = 0xed
	saltArticles  = 0xa7
	saltDeep      = 0xdd
	saltTelemetry = 0x7c
	saltEvents    = 0xe7
)

// epoch is the start of the generated data; fixed so that the data does not
// depend on the day it was made.
var epoch = time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)

const hexDigits = "0123456789abcdef"

// appendID appends the id of record index of the table with the given salt as
// a UUID in text form. The ids follow the layout of a version 7 UUID (a
// timestamp first, the way the server makes them) and increase with the
// index, so that a table filled in order keeps its primary key index compact,
// as it does when records come in one by one.
func appendID(b []byte, seed int64, salt uint64, index int64) []byte {
	r := newRand(seed, saltID^salt<<8, index)
	ms := uint64(epoch.UnixMilli()) + uint64(index)
	rnd := r.next()
	rnd2 := r.next()
	var raw [16]byte
	raw[0], raw[1], raw[2] = byte(ms>>40), byte(ms>>32), byte(ms>>24)
	raw[3], raw[4], raw[5] = byte(ms>>16), byte(ms>>8), byte(ms)
	raw[6] = 0x70 | byte(rnd>>60)&0x0f
	raw[7] = byte(rnd >> 52)
	raw[8] = 0x80 | byte(rnd2>>56)&0x3f
	for i := 9; i < 16; i++ {
		raw[i] = byte(rnd2 >> (8 * (i - 9)))
	}
	for i, c := range raw {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			b = append(b, '-')
		}
		b = append(b, hexDigits[c>>4], hexDigits[c&0x0f])
	}
	return b
}

// idString returns the id as text, for tests and manifests.
func idString(seed int64, salt uint64, index int64) string {
	return string(appendID(make([]byte, 0, 36), seed, salt, index))
}

// appendTimestamp appends a timestamptz in a form COPY reads (UTC).
func appendTimestamp(b []byte, t time.Time) []byte {
	return t.UTC().AppendFormat(b, "2006-01-02 15:04:05.000000+00")
}

// appendDate appends a date.
func appendDate(b []byte, t time.Time) []byte {
	return t.UTC().AppendFormat(b, "2006-01-02")
}

// appendDecimal appends x with the given number of decimals.
func appendDecimal(b []byte, x float64, decimals int) []byte {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		x = 0
	}
	return strconv.AppendFloat(b, x, 'f', decimals, 64)
}

// appendPadded appends n as a decimal with at least width digits.
func appendPadded(b []byte, n int64, width int) []byte {
	s := strconv.FormatInt(n, 10)
	for i := len(s); i < width; i++ {
		b = append(b, '0')
	}
	return append(b, s...)
}

// appendText appends s as one field of COPY's text format: the characters
// backslash, tab, newline and carriage return are escaped.
func appendText(b []byte, s string) []byte {
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\':
			b = append(b, '\\', '\\')
		case '\t':
			b = append(b, '\\', 't')
		case '\n':
			b = append(b, '\\', 'n')
		case '\r':
			b = append(b, '\\', 'r')
		default:
			b = append(b, c)
		}
	}
	return b
}

// null is how COPY's text format writes NULL.
const null = `\N`
