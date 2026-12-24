// Package sqlengine runs read-only, Postgres-flavoured SQL over rows a Catalog provides. It knows nothing about where rows come from.
package sqlengine

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Type is a SQL type; Null is the type of NULL and of a quoted literal nothing has given a type yet.
type Type uint8

const (
	Null Type = iota
	Bool
	Int
	Float
	Decimal
	Text
	Bytes
	Date
	Timestamp
	TimestampTZ
	Time
	Interval
	JSON
)

var typeNames = [...]string{"unknown", "boolean", "bigint", "double precision", "numeric", "text", "bytea", "date",
	"timestamp without time zone", "timestamp with time zone", "time", "interval", "jsonb"}

func (typ Type) String() string { return typeNames[typ] }

func (typ Type) numeric() bool  { return typ == Int || typ == Float || typ == Decimal }
func (typ Type) temporal() bool { return typ == Date || typ == Timestamp || typ == TimestampTZ }

// Value is one cell; the zero Value is NULL. Times are microseconds since 1970 in UTC, dates are days.
type Value struct {
	K Type
	N int64
	S string
	X any
}

// Span is an interval.
type Span struct{ Months, Days, Micros int64 }

func NewBool(value bool) Value {
	if value {
		return Value{K: Bool, N: 1}
	}
	return Value{K: Bool}
}
func NewInt(value int64) Value               { return Value{K: Int, N: value} }
func NewFloat(value float64) Value           { return Value{K: Float, N: int64(math.Float64bits(value))} }
func NewText(value string) Value             { return Value{K: Text, S: value} }
func NewDecimal(value decimal.Decimal) Value { return Value{K: Decimal, X: value} }
func NewJSON(value any) Value                { return Value{K: JSON, X: value} }

func (value Value) IsNull() bool    { return value.K == Null }
func (value Value) isTrue() bool    { return value.K == Bool && value.N != 0 }
func (value Value) Float() float64  { return math.Float64frombits(uint64(value.N)) }
func (value Value) Time() time.Time { return time.UnixMicro(value.N).UTC() }
func (value Value) dec() decimal.Decimal {
	switch value.K {
	case Decimal:
		return value.X.(decimal.Decimal)
	case Int:
		return decimal.NewFromInt(value.N)
	}
	return decimal.NewFromFloat(value.Float())
}

func (value Value) asFloat() float64 {
	switch value.K {
	case Int:
		return float64(value.N)
	case Decimal:
		number, _ := value.X.(decimal.Decimal).Float64()
		return number
	}
	return value.Float()
}

const microsPerDay = 24 * 60 * 60 * 1_000_000

func (value Value) micros() int64 {
	if value.K == Date {
		return value.N * microsPerDay
	}
	return value.N
}

func (value Value) span() Span { return value.X.(Span) }

func (span Span) approximateMicros() int64 {
	return (span.Months*30+span.Days)*microsPerDay + span.Micros
}

// size is roughly the memory a kept value takes.
func (value Value) size() int64 {
	size := int64(48 + len(value.S))
	switch value.K {
	case Decimal:
		size += 48
	case JSON:
		size += jsonSize(value.X)
	}
	return size
}

func jsonSize(value any) int64 {
	switch typed := value.(type) {
	case string:
		return int64(len(typed)) + 16
	case []any:
		size := int64(24)
		for _, element := range typed {
			size += 16 + jsonSize(element)
		}
		return size
	case map[string]any:
		size := int64(48)
		for key, element := range typed {
			size += int64(len(key)) + 32 + jsonSize(element)
		}
		return size
	}
	return 16
}

func order[Number int64 | float64](left, right Number) int {
	switch {
	case left < right:
		return -1
	case left > right:
		return 1
	}
	return 0
}

// compareFloats sorts NaN after everything, as Postgres does.
func compareFloats(left, right float64) int {
	leftNaN, rightNaN := math.IsNaN(left), math.IsNaN(right)
	switch {
	case leftNaN && rightNaN:
		return 0
	case leftNaN:
		return 1
	case rightNaN:
		return -1
	}
	return order(left, right)
}

// Compare orders two non-NULL values of comparable types; text compares by bytes.
func Compare(left, right Value) int {
	switch {
	case left.K == Int && right.K == Int:
		return order(left.N, right.N)
	case left.K.numeric() && right.K.numeric():
		if left.K == Float || right.K == Float {
			return compareFloats(left.asFloat(), right.asFloat())
		}
		return left.dec().Cmp(right.dec())
	case left.K.temporal() && right.K.temporal():
		if left.K == Date && right.K == Date {
			return order(left.N, right.N)
		}
		return order(left.micros(), right.micros())
	}
	switch left.K {
	case Text, Bytes:
		return strings.Compare(left.S, right.S)
	case Interval:
		return order(left.span().approximateMicros(), right.span().approximateMicros())
	case JSON:
		return bytes.Compare(jsonBytes(left.X), jsonBytes(right.X))
	}
	return order(left.N, right.N)
}

func jsonBytes(value any) []byte {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return []byte(fmt.Sprintf("%q", fmt.Sprint(value)))
	}
	return bytes.TrimRight(buffer.Bytes(), "\n")
}

// appendKey writes a value so that equal values (and only those) give equal bytes.
func appendKey(key []byte, value Value) []byte {
	key = append(key, byte(value.K))
	switch value.K {
	case Null:
	case Text, Bytes:
		key = binary.AppendUvarint(key, uint64(len(value.S)))
		key = append(key, value.S...)
	case Float:
		number := value.Float()
		if number == 0 {
			number = 0 // -0 equals 0
		}
		bits := math.Float64bits(number)
		if math.IsNaN(number) {
			bits = math.Float64bits(math.NaN())
		} else if number == 0 {
			bits = 0
		}
		key = binary.BigEndian.AppendUint64(key, bits)
	case Decimal:
		text := value.X.(decimal.Decimal).String()
		key = binary.AppendUvarint(key, uint64(len(text)))
		key = append(key, text...)
	case Interval:
		key = binary.BigEndian.AppendUint64(key, uint64(value.span().approximateMicros()))
	case JSON:
		text := jsonBytes(value.X)
		key = binary.AppendUvarint(key, uint64(len(text)))
		key = append(key, text...)
	default:
		key = binary.BigEndian.AppendUint64(key, uint64(value.N))
	}
	return key
}

func formatFloat(number float64) string {
	switch {
	case math.IsNaN(number):
		return "NaN"
	case math.IsInf(number, 1):
		return "Infinity"
	case math.IsInf(number, -1):
		return "-Infinity"
	case number == 0:
		return "0"
	}
	if magnitude := math.Abs(number); magnitude < 1e-4 || magnitude >= 1e15 {
		return strconv.FormatFloat(number, 'e', -1, 64)
	}
	return strconv.FormatFloat(number, 'f', -1, 64)
}

func formatDecimal(number decimal.Decimal) string {
	if number.Exponent() < 0 {
		return number.StringFixed(-number.Exponent())
	}
	return number.String()
}

func formatClock(micros int64) string {
	return time.UnixMicro(micros).UTC().Format("15:04:05.999999")
}

func (span Span) String() string {
	var parts []string
	plural := func(count int64, unit string) {
		if count == 0 {
			return
		}
		if count != 1 && count != -1 {
			unit += "s"
		}
		parts = append(parts, fmt.Sprintf("%d %s", count, unit))
	}
	plural(span.Months/12, "year")
	switch months := span.Months % 12; months {
	case 0:
	case 1, -1:
		parts = append(parts, fmt.Sprintf("%d mon", months))
	default:
		parts = append(parts, fmt.Sprintf("%d mons", months))
	}
	plural(span.Days, "day")
	if span.Micros != 0 || len(parts) == 0 {
		micros, sign := span.Micros, ""
		if micros < 0 {
			micros, sign = -micros, "-"
		}
		seconds := micros / 1_000_000
		clock := fmt.Sprintf("%s%02d:%02d:%02d", sign, seconds/3600, seconds/60%60, seconds%60)
		if fraction := micros % 1_000_000; fraction != 0 {
			clock += strings.TrimRight(fmt.Sprintf(".%06d", fraction), "0")
		}
		parts = append(parts, clock)
	}
	return strings.Join(parts, " ")
}

// String is the value's text, as `::text` gives it.
func (value Value) String() string {
	switch value.K {
	case Null:
		return ""
	case Bool:
		return strconv.FormatBool(value.N != 0)
	case Int:
		return strconv.FormatInt(value.N, 10)
	case Float:
		return formatFloat(value.Float())
	case Decimal:
		return formatDecimal(value.X.(decimal.Decimal))
	case Text:
		return value.S
	case Bytes:
		return `\x` + hex.EncodeToString([]byte(value.S))
	case Date:
		return time.UnixMicro(value.N * microsPerDay).UTC().Format(time.DateOnly)
	case Timestamp:
		return value.Time().Format("2006-01-02 15:04:05.999999")
	case TimestampTZ:
		return value.Time().Format("2006-01-02 15:04:05.999999+00")
	case Time:
		return formatClock(value.N)
	case Interval:
		return value.span().String()
	}
	return string(jsonBytes(value.X))
}

var timestampLayouts = []string{
	"2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999Z0700", "2006-01-02 15:04:05.999999999Z07",
	"2006-01-02 15:04:05.999999999", "2006-01-02 15:04", "2006-01-02",
}

func parseTimestamp(text string) (int64, bool) {
	text = strings.TrimSpace(text)
	if len(text) > 10 && (text[10] == 'T' || text[10] == 't') {
		text = text[:10] + " " + text[11:]
	}
	if strings.HasSuffix(text, " UTC") {
		text = strings.TrimSuffix(text, " UTC")
	}
	for _, layout := range timestampLayouts {
		if parsed, err := time.Parse(layout, text); err == nil {
			return parsed.UnixMicro(), true
		}
	}
	return 0, false
}

var intervalUnits = map[string]Span{
	"year": {Months: 12}, "yr": {Months: 12}, "y": {Months: 12}, "month": {Months: 1}, "mon": {Months: 1}, "week": {Days: 7}, "w": {Days: 7},
	"day": {Days: 1}, "d": {Days: 1}, "hour": {Micros: 3_600_000_000}, "hr": {Micros: 3_600_000_000}, "h": {Micros: 3_600_000_000},
	"minute": {Micros: 60_000_000}, "min": {Micros: 60_000_000}, "m": {Micros: 60_000_000}, "second": {Micros: 1_000_000}, "sec": {Micros: 1_000_000}, "s": {Micros: 1_000_000},
	"millisecond": {Micros: 1000}, "ms": {Micros: 1000}, "microsecond": {Micros: 1}, "us": {Micros: 1},
}

func parseInterval(text string) (Span, bool) {
	var total Span
	words := strings.Fields(strings.ToLower(text))
	if len(words) == 0 {
		return total, false
	}
	for index := 0; index < len(words); index++ {
		word := words[index]
		if strings.Contains(word, ":") {
			negative := strings.HasPrefix(word, "-")
			parts := strings.Split(strings.TrimLeft(word, "+-"), ":")
			if len(parts) < 2 || len(parts) > 3 {
				return total, false
			}
			micros, unit := 0.0, 3600.0
			for _, part := range parts {
				number, err := strconv.ParseFloat(part, 64)
				if err != nil {
					return total, false
				}
				micros += number * unit * 1e6
				unit /= 60
			}
			if negative {
				micros = -micros
			}
			total.Micros += int64(math.Round(micros))
			continue
		}
		split := strings.LastIndexAny(word, "0123456789.") + 1
		unitName := word[split:]
		number, err := strconv.ParseFloat(word[:split], 64)
		if err != nil {
			return total, false
		}
		if unitName == "" {
			index++
			if index >= len(words) {
				return total, false
			}
			unitName = words[index]
		}
		unit, known := intervalUnits[unitName]
		if !known {
			unit, known = intervalUnits[strings.TrimSuffix(unitName, "s")]
		}
		if !known {
			return total, false
		}
		months := number * float64(unit.Months)
		days := number*float64(unit.Days) + (months-math.Trunc(months))*30
		total.Months += int64(months)
		total.Days += int64(days)
		total.Micros += int64(math.Round(number*float64(unit.Micros) + (days-math.Trunc(days))*microsPerDay))
	}
	return total, true
}

func parseBool(text string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "t", "true", "yes", "y", "on", "1":
		return true, true
	case "f", "false", "no", "n", "off", "0":
		return false, true
	}
	return false, false
}

func parseJSON(text string) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var parsed any
	if err := decoder.Decode(&parsed); err != nil {
		return nil, err
	}
	if decoder.More() {
		return nil, fmt.Errorf("text after the JSON value")
	}
	return parsed, nil
}

func floorDiv(value, divisor int64) int64 {
	quotient := value / divisor
	if value%divisor < 0 {
		quotient--
	}
	return quotient
}

func canCast(from, to Type) bool {
	switch {
	case from == to, from == Null, from == Text, to == Text, to == JSON:
		return true
	case from.numeric() && to.numeric(), from.temporal() && to.temporal():
		return true
	case from == Bool && to == Int, from == Int && to == Bool:
		return true
	case (from == Timestamp || from == TimestampTZ) && to == Time:
		return true
	case from == JSON:
		return to.numeric() || to == Bool
	}
	return false
}

// Cast converts a value; text that does not parse is an error, as in Postgres.
func Cast(value Value, to Type) (Value, error) {
	if value.K == to || value.K == Null || to == Null {
		return value, nil
	}
	invalid := func() (Value, error) {
		text := value.String()
		if len(text) > 60 {
			text = text[:60] + "…"
		}
		return Value{}, fmt.Errorf("invalid input syntax for type %s: %q", to, text)
	}
	if to == Text {
		if value.K == Bytes {
			return NewText(value.String()), nil
		}
		return NewText(value.String()), nil
	}
	if value.K == JSON && to != JSON {
		switch typed := value.X.(type) {
		case nil:
			return Value{}, nil
		case json.Number:
			value = NewText(typed.String())
		case bool, float64, int64:
			value = NewText(fmt.Sprint(typed))
		case string:
			value = NewText(typed)
		default:
			return invalid()
		}
	}
	switch to {
	case Bool:
		if value.K == Int {
			return NewBool(value.N != 0), nil
		}
		if parsed, ok := parseBool(value.S); ok && value.K == Text {
			return NewBool(parsed), nil
		}
	case Int:
		switch value.K {
		case Bool:
			return NewInt(value.N), nil
		case Float:
			rounded := math.RoundToEven(value.Float())
			if !(rounded >= -9.223372036854775e18 && rounded <= 9.223372036854775e18) {
				return Value{}, fmt.Errorf("bigint out of range")
			}
			return NewInt(int64(rounded)), nil
		case Decimal:
			rounded := value.dec().Round(0).BigInt()
			if !rounded.IsInt64() {
				return Value{}, fmt.Errorf("bigint out of range")
			}
			return NewInt(rounded.Int64()), nil
		case Text:
			if parsed, err := strconv.ParseInt(strings.TrimSpace(value.S), 10, 64); err == nil {
				return NewInt(parsed), nil
			}
		}
	case Float:
		if value.K.numeric() {
			return NewFloat(value.asFloat()), nil
		}
		if parsed, err := strconv.ParseFloat(strings.TrimSpace(value.S), 64); err == nil && value.K == Text {
			return NewFloat(parsed), nil
		}
	case Decimal:
		if value.K == Float && (math.IsNaN(value.Float()) || math.IsInf(value.Float(), 0)) {
			return Value{}, fmt.Errorf("cannot convert %s to numeric", value)
		}
		if value.K.numeric() {
			return NewDecimal(value.dec()), nil
		}
		if text := strings.TrimSpace(value.S); value.K == Text && len(text) < 2000 {
			if parsed, err := decimal.NewFromString(text); err == nil && parsed.Exponent() < 10000 && parsed.Exponent() > -10000 {
				return NewDecimal(parsed), nil
			}
		}
	case Bytes:
		if value.K == Text {
			if strings.HasPrefix(value.S, `\x`) {
				if decoded, err := hex.DecodeString(value.S[2:]); err == nil {
					return Value{K: Bytes, S: string(decoded)}, nil
				}
				return invalid()
			}
			return Value{K: Bytes, S: value.S}, nil
		}
	case Date:
		if value.K.temporal() {
			return Value{K: Date, N: floorDiv(value.micros(), microsPerDay)}, nil
		}
		if micros, ok := parseTimestamp(value.S); ok && value.K == Text {
			return Value{K: Date, N: floorDiv(micros, microsPerDay)}, nil
		}
	case Timestamp, TimestampTZ:
		if value.K.temporal() {
			return Value{K: to, N: value.micros()}, nil
		}
		if micros, ok := parseTimestamp(value.S); ok && value.K == Text {
			return Value{K: to, N: micros}, nil
		}
	case Time:
		if value.K.temporal() {
			return Value{K: Time, N: value.micros() - floorDiv(value.micros(), microsPerDay)*microsPerDay}, nil
		}
		if value.K == Text {
			for _, layout := range []string{"15:04:05.999999", "15:04"} {
				if parsed, err := time.Parse(layout, strings.TrimSpace(value.S)); err == nil {
					sinceMidnight := parsed.Sub(parsed.Truncate(24 * time.Hour))
					return Value{K: Time, N: sinceMidnight.Microseconds()}, nil
				}
			}
		}
	case Interval:
		if span, ok := parseInterval(value.S); ok && value.K == Text {
			return Value{K: Interval, X: span}, nil
		}
	case JSON:
		switch value.K {
		case Text:
			if parsed, err := parseJSON(value.S); err == nil {
				return NewJSON(parsed), nil
			}
		case Bool:
			return NewJSON(value.N != 0), nil
		case Int, Float, Decimal:
			return NewJSON(json.Number(value.String())), nil
		default:
			return NewJSON(value.String()), nil
		}
	}
	return invalid()
}

func addSpan(micros int64, span Span, sign int64) int64 {
	moment := time.UnixMicro(micros).UTC()
	if span.Months != 0 {
		months := int(sign * span.Months)
		first := time.Date(moment.Year(), moment.Month(), 1, moment.Hour(), moment.Minute(), moment.Second(), moment.Nanosecond(), time.UTC).AddDate(0, months, 0)
		lastDay := first.AddDate(0, 1, -1).Day() // Jan 31 + 1 month is the end of February
		moment = first.AddDate(0, 0, min(moment.Day(), lastDay)-1)
	}
	return moment.UnixMicro() + sign*(span.Days*microsPerDay+span.Micros)
}
