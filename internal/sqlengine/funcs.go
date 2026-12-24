package sqlengine

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shopspring/decimal"
)

// scalarFunc is called once per row; params and result use the type letters of coerceArg ('0', '1' = like that argument).
type scalarFunc struct {
	params   string
	min      int
	variadic bool
	result   byte
	nullSafe bool
	volatile bool
	call     func(args []Value) (Value, error)
}

// maxTextBytes bounds what one function call may build (repeat, lpad).
const maxTextBytes = 16 << 20

func textFunc(params string, min int, call func(args []Value) string) *scalarFunc {
	return &scalarFunc{params: params, min: min, result: 't', call: func(args []Value) (Value, error) { return NewText(call(args)), nil }}
}

func floatFunc(params string, min int, call func(args []float64) (float64, error)) *scalarFunc {
	return &scalarFunc{params: params, min: min, result: 'f', call: func(args []Value) (Value, error) {
		numbers := make([]float64, len(args))
		for index, arg := range args {
			numbers[index] = arg.asFloat()
		}
		result, err := call(numbers)
		return NewFloat(result), err
	}}
}

func substring(text string, start, length int64, hasLength bool) (string, error) {
	if hasLength && length < 0 {
		return "", fmt.Errorf("negative substring length")
	}
	count := int64(len(text))
	ascii := isASCII(text)
	var runes []rune
	if !ascii {
		runes = []rune(text)
		count = int64(len(runes))
	}
	end := count
	if hasLength && start-1+length < end {
		end = start - 1 + length
	}
	begin := max(start-1, 0)
	if begin >= end {
		return "", nil
	}
	if ascii {
		return text[begin:end], nil
	}
	return string(runes[begin:end]), nil
}

func pad(text string, length int64, fill string, left bool) (string, error) {
	if length > maxTextBytes {
		return "", fmt.Errorf("result is too long")
	}
	runes, fillRunes := []rune(text), []rune(fill)
	if int64(len(runes)) >= length || len(fillRunes) == 0 {
		return string(runes[:max(min(int64(len(runes)), length), 0)]), nil
	}
	padding := make([]rune, 0, length-int64(len(runes)))
	for int64(len(padding)) < length-int64(len(runes)) {
		padding = append(padding, fillRunes[len(padding)%len(fillRunes)])
	}
	if left {
		return string(padding) + text, nil
	}
	return text + string(padding), nil
}

var regexCache sync.Map

func cachedRegex(pattern string) (*regexp.Regexp, error) {
	if cached, found := regexCache.Load(pattern); found {
		return cached.(*regexp.Regexp), nil
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid regular expression: %v", err)
	}
	regexCache.Store(pattern, compiled)
	return compiled, nil
}

var backReference = regexp.MustCompile(`\\(\d)`)

func regexpReplace(args []Value) (Value, error) {
	flags := ""
	if len(args) > 3 {
		flags = args[3].S
	}
	pattern := args[1].S
	if strings.Contains(flags, "i") {
		pattern = "(?i)" + pattern
	}
	compiled, err := cachedRegex(pattern)
	if err != nil {
		return Value{}, err
	}
	replacement := backReference.ReplaceAllString(strings.ReplaceAll(args[2].S, "$", "$$"), "$${$1}")
	if strings.Contains(flags, "g") {
		return NewText(compiled.ReplaceAllString(args[0].S, replacement)), nil
	}
	location := compiled.FindStringSubmatchIndex(args[0].S)
	if location == nil {
		return args[0], nil
	}
	replaced := compiled.ExpandString(nil, replacement, args[0].S, location)
	return NewText(args[0].S[:location[0]] + string(replaced) + args[0].S[location[1]:]), nil
}

func roundTo(value Value, digits int64, truncate bool) (Value, error) {
	if digits > 100 || digits < -100 {
		return Value{}, fmt.Errorf("too many digits")
	}
	switch value.K {
	case Int:
		if digits >= 0 {
			return value, nil
		}
		return Cast(mustRound(NewDecimal(value.dec()), digits, truncate), Int)
	case Decimal:
		return mustRound(value, digits, truncate), nil
	}
	scale := math.Pow(10, float64(digits))
	number := value.Float() * scale
	if truncate {
		number = math.Trunc(number)
	} else {
		number = math.Round(number)
	}
	if math.IsInf(number, 0) || math.IsNaN(number) {
		return value, nil
	}
	return NewFloat(number / scale), nil
}

func mustRound(value Value, digits int64, truncate bool) Value {
	if truncate {
		return NewDecimal(value.dec().Truncate(int32(digits)))
	}
	return NewDecimal(value.dec().Round(int32(digits)))
}

func numberFunc(float func(float64) float64, dec func(decimal.Decimal) decimal.Decimal, whole func(int64) (int64, error)) *scalarFunc {
	return &scalarFunc{params: "n", min: 1, result: '0', call: func(args []Value) (Value, error) {
		switch args[0].K {
		case Int:
			result, err := whole(args[0].N)
			return NewInt(result), err
		case Decimal:
			return NewDecimal(dec(args[0].dec())), nil
		}
		return NewFloat(float(args[0].Float())), nil
	}}
}

func sameInt(number int64) (int64, error) { return number, nil }

func truncateTime(unit string, micros int64) (int64, error) {
	moment := time.UnixMicro(micros).UTC()
	year, month, day := moment.Date()
	switch strings.TrimSuffix(strings.ToLower(unit), "s") {
	case "microsecond":
		return micros, nil
	case "millisecond":
		return floorDiv(micros, 1000) * 1000, nil
	case "second":
		return floorDiv(micros, 1_000_000) * 1_000_000, nil
	case "minute":
		return floorDiv(micros, 60_000_000) * 60_000_000, nil
	case "hour":
		return floorDiv(micros, 3_600_000_000) * 3_600_000_000, nil
	case "day":
		return floorDiv(micros, microsPerDay) * microsPerDay, nil
	case "week":
		days := floorDiv(micros, microsPerDay)
		return (days - ((days+3)%7+7)%7) * microsPerDay, nil
	case "month":
		return time.Date(year, month, 1, 0, 0, 0, 0, time.UTC).UnixMicro(), nil
	case "quarter":
		return time.Date(year, (month-1)/3*3+1, 1, 0, 0, 0, 0, time.UTC).UnixMicro(), nil
	case "year":
		return time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro(), nil
	}
	_ = day
	return 0, fmt.Errorf("unknown unit %q: use second, minute, hour, day, week, month, quarter or year", unit)
}

func datePart(unit string, value Value) (float64, error) {
	unit = strings.TrimSuffix(strings.ToLower(unit), "s")
	if value.K == Interval {
		span := value.span()
		switch unit {
		case "epoch":
			return float64(span.Months*30*86400+span.Days*86400) + float64(span.Micros)/1e6, nil
		case "year":
			return float64(span.Months / 12), nil
		case "month":
			return float64(span.Months % 12), nil
		case "day":
			return float64(span.Days), nil
		case "hour":
			return float64(span.Micros / 3_600_000_000), nil
		case "minute":
			return float64(span.Micros / 60_000_000 % 60), nil
		case "second":
			return float64(span.Micros%60_000_000) / 1e6, nil
		}
		return 0, fmt.Errorf("unknown interval field %q", unit)
	}
	micros := value.micros()
	if value.K == Time {
		micros = value.N
	}
	moment := time.UnixMicro(micros).UTC()
	switch unit {
	case "epoch":
		return float64(micros) / 1e6, nil
	case "year":
		return float64(moment.Year()), nil
	case "quarter":
		return float64((moment.Month()-1)/3 + 1), nil
	case "month":
		return float64(moment.Month()), nil
	case "week":
		_, week := moment.ISOWeek()
		return float64(week), nil
	case "day":
		return float64(moment.Day()), nil
	case "dow":
		return float64(moment.Weekday()), nil
	case "isodow":
		return float64((int(moment.Weekday())+6)%7 + 1), nil
	case "doy":
		return float64(moment.YearDay()), nil
	case "hour":
		return float64(moment.Hour()), nil
	case "minute":
		return float64(moment.Minute()), nil
	case "second":
		return float64(moment.Second()) + float64(moment.Nanosecond()/1000)/1e6, nil
	case "millisecond":
		return float64(moment.Second())*1e3 + float64(moment.Nanosecond()/1000)/1e3, nil
	case "microsecond":
		return float64(moment.Second())*1e6 + float64(moment.Nanosecond()/1000), nil
	}
	return 0, fmt.Errorf("unknown date field %q", unit)
}

func dateDiff(unit string, from, to int64) (int64, error) {
	steps := map[string]int64{"microsecond": 1, "millisecond": 1000, "second": 1_000_000, "minute": 60_000_000, "hour": 3_600_000_000, "day": microsPerDay}
	unit = strings.TrimSuffix(strings.ToLower(unit), "s")
	if step, found := steps[unit]; found {
		return floorDiv(to, step) - floorDiv(from, step), nil
	}
	start, end := time.UnixMicro(from).UTC(), time.UnixMicro(to).UTC()
	months := int64(end.Year()*12+int(end.Month())) - int64(start.Year()*12+int(start.Month()))
	switch unit {
	case "week":
		return floorDiv(floorDiv(to, microsPerDay)+3, 7) - floorDiv(floorDiv(from, microsPerDay)+3, 7), nil
	case "month":
		return months, nil
	case "quarter":
		return floorDiv(int64(end.Year()*12+int(end.Month())-1), 3) - floorDiv(int64(start.Year()*12+int(start.Month())-1), 3), nil
	case "year":
		return int64(end.Year() - start.Year()), nil
	}
	return 0, fmt.Errorf("unknown unit %q", unit)
}

var toCharFields = []struct {
	pattern string
	write   func(moment time.Time) string
}{
	{"YYYY", func(moment time.Time) string { return fmt.Sprintf("%04d", moment.Year()) }},
	{"YY", func(moment time.Time) string { return fmt.Sprintf("%02d", moment.Year()%100) }},
	{"Month", func(moment time.Time) string { return moment.Month().String() }},
	{"Mon", func(moment time.Time) string { return moment.Month().String()[:3] }},
	{"MM", func(moment time.Time) string { return fmt.Sprintf("%02d", int(moment.Month())) }},
	{"MI", func(moment time.Time) string { return fmt.Sprintf("%02d", moment.Minute()) }},
	{"MS", func(moment time.Time) string { return fmt.Sprintf("%03d", moment.Nanosecond()/1_000_000) }},
	{"DDD", func(moment time.Time) string { return fmt.Sprintf("%03d", moment.YearDay()) }},
	{"DD", func(moment time.Time) string { return fmt.Sprintf("%02d", moment.Day()) }},
	{"Day", func(moment time.Time) string { return moment.Weekday().String() }},
	{"Dy", func(moment time.Time) string { return moment.Weekday().String()[:3] }},
	{"HH24", func(moment time.Time) string { return fmt.Sprintf("%02d", moment.Hour()) }},
	{"HH12", func(moment time.Time) string { return fmt.Sprintf("%02d", (moment.Hour()+11)%12+1) }},
	{"HH", func(moment time.Time) string { return fmt.Sprintf("%02d", (moment.Hour()+11)%12+1) }},
	{"SS", func(moment time.Time) string { return fmt.Sprintf("%02d", moment.Second()) }},
	{"US", func(moment time.Time) string { return fmt.Sprintf("%06d", moment.Nanosecond()/1000) }},
	{"AM", func(moment time.Time) string { return moment.Format("PM") }},
	{"PM", func(moment time.Time) string { return moment.Format("PM") }},
	{"IW", func(moment time.Time) string { _, week := moment.ISOWeek(); return fmt.Sprintf("%02d", week) }},
	{"Q", func(moment time.Time) string { return fmt.Sprint((moment.Month()-1)/3 + 1) }},
}

func toChar(moment time.Time, format string) string {
	var out strings.Builder
scan:
	for len(format) > 0 {
		if format[0] == '"' {
			if end := strings.IndexByte(format[1:], '"'); end >= 0 {
				out.WriteString(format[1 : end+1])
				format = format[end+2:]
				continue
			}
		}
		for _, field := range toCharFields {
			if strings.HasPrefix(format, field.pattern) {
				out.WriteString(field.write(moment))
				format = format[len(field.pattern):]
				continue scan
			}
		}
		out.WriteByte(format[0])
		format = format[1:]
	}
	return out.String()
}

func jsonGet(document any, key Value) (any, bool) {
	switch typed := document.(type) {
	case map[string]any:
		if key.K == Text {
			found, exists := typed[key.S]
			return found, exists
		}
	case []any:
		if key.K == Int {
			index := key.N
			if index < 0 {
				index += int64(len(typed))
			}
			if index >= 0 && index < int64(len(typed)) {
				return typed[index], true
			}
		}
	}
	return nil, false
}

func jsonText(value any) Value {
	switch typed := value.(type) {
	case nil:
		return Value{}
	case string:
		return NewText(typed)
	}
	return NewText(string(jsonBytes(value)))
}

func jsonPath(args []Value) (any, bool) {
	current := args[0].X
	for _, key := range args[1:] {
		step := key
		if _, isArray := current.([]any); isArray && key.K == Text {
			if index, err := Cast(key, Int); err == nil {
				step = index
			}
		}
		next, found := jsonGet(current, step)
		if !found {
			return nil, false
		}
		current = next
	}
	return current, true
}

// toJSON is a value as JSON data.
func toJSON(value Value) any {
	switch value.K {
	case Null:
		return nil
	case Bool:
		return value.N != 0
	case Int, Decimal:
		return json.Number(value.String())
	case Float:
		if number := value.Float(); !math.IsNaN(number) && !math.IsInf(number, 0) {
			return json.Number(formatFloat(number))
		}
	case JSON:
		return value.X
	}
	return value.String()
}

func extreme(greatest bool) *scalarFunc {
	return &scalarFunc{params: "u", min: 1, variadic: true, result: 'u', nullSafe: true, call: func(args []Value) (Value, error) {
		best := Value{}
		for _, arg := range args {
			if arg.IsNull() {
				continue
			}
			if order := 0; !best.IsNull() {
				if order = Compare(arg, best); greatest && order <= 0 || !greatest && order >= 0 {
					continue
				}
			}
			best = arg
		}
		return best, nil
	}}
}

var scalarFuncs map[string]*scalarFunc

func init() {
	trim := func(cut func(text, set string) string) *scalarFunc {
		return textFunc("tt", 1, func(args []Value) string {
			set := " "
			if len(args) > 1 {
				set = args[1].S
			}
			return cut(args[0].S, set)
		})
	}
	boolFunc := func(params string, call func(args []Value) bool) *scalarFunc {
		return &scalarFunc{params: params, min: len(params), result: 'b', call: func(args []Value) (Value, error) { return NewBool(call(args)), nil }}
	}
	domain := func(name string, valid func(float64) bool, call func(float64) float64) *scalarFunc {
		return floatFunc("f", 1, func(args []float64) (float64, error) {
			if !valid(args[0]) {
				return 0, fmt.Errorf("cannot take %s of %v", name, args[0])
			}
			return call(args[0]), nil
		})
	}
	positive := func(number float64) bool { return number > 0 }
	scalarFuncs = map[string]*scalarFunc{
		"lower":  textFunc("t", 1, func(args []Value) string { return strings.ToLower(args[0].S) }),
		"upper":  textFunc("t", 1, func(args []Value) string { return strings.ToUpper(args[0].S) }),
		"length": {params: "t", min: 1, result: 'i', call: func(args []Value) (Value, error) { return NewInt(int64(utf8.RuneCountInString(args[0].S))), nil }},
		"trim":   trim(strings.Trim),
		"ltrim":  trim(strings.TrimLeft),
		"rtrim":  trim(strings.TrimRight),
		"substring": {params: "tii", min: 2, result: 't', call: func(args []Value) (Value, error) {
			length := int64(0)
			if len(args) > 2 {
				length = args[2].N
			}
			text, err := substring(args[0].S, args[1].N, length, len(args) > 2)
			return NewText(text), err
		}},
		"left": {params: "ti", min: 2, result: 't', call: func(args []Value) (Value, error) {
			count := args[1].N
			if count < 0 {
				count = max(int64(utf8.RuneCountInString(args[0].S))+count, 0)
			}
			text, err := substring(args[0].S, 1, count, true)
			return NewText(text), err
		}},
		"right": {params: "ti", min: 2, result: 't', call: func(args []Value) (Value, error) {
			total, count := int64(utf8.RuneCountInString(args[0].S)), args[1].N
			if count < 0 {
				count = max(total+count, 0)
			}
			text, err := substring(args[0].S, max(total-count, 0)+1, count, true)
			return NewText(text), err
		}},
		"replace": textFunc("ttt", 3, func(args []Value) string { return strings.ReplaceAll(args[0].S, args[1].S, args[2].S) }),
		"strpos": {params: "tt", min: 2, result: 'i', call: func(args []Value) (Value, error) {
			index := strings.Index(args[0].S, args[1].S)
			if index < 0 {
				return NewInt(0), nil
			}
			return NewInt(int64(utf8.RuneCountInString(args[0].S[:index])) + 1), nil
		}},
		"starts_with": boolFunc("tt", func(args []Value) bool { return strings.HasPrefix(args[0].S, args[1].S) }),
		"ends_with":   boolFunc("tt", func(args []Value) bool { return strings.HasSuffix(args[0].S, args[1].S) }),
		"contains":    boolFunc("tt", func(args []Value) bool { return strings.Contains(args[0].S, args[1].S) }),
		"split_part": {params: "tti", min: 3, result: 't', call: func(args []Value) (Value, error) {
			if args[1].S == "" || args[2].N == 0 {
				return NewText(""), nil
			}
			parts := strings.Split(args[0].S, args[1].S)
			index := args[2].N - 1
			if args[2].N < 0 {
				index = int64(len(parts)) + args[2].N
			}
			if index < 0 || index >= int64(len(parts)) {
				return NewText(""), nil
			}
			return NewText(parts[index]), nil
		}},
		"concat": {params: "a", variadic: true, result: 't', nullSafe: true, call: func(args []Value) (Value, error) {
			var out strings.Builder
			for _, arg := range args {
				out.WriteString(arg.String())
			}
			return NewText(out.String()), nil
		}},
		"concat_ws": {params: "ta", min: 1, variadic: true, result: 't', nullSafe: true, call: func(args []Value) (Value, error) {
			if args[0].IsNull() {
				return Value{}, nil
			}
			var parts []string
			for _, arg := range args[1:] {
				if !arg.IsNull() {
					parts = append(parts, arg.String())
				}
			}
			return NewText(strings.Join(parts, args[0].S)), nil
		}},
		"lpad": {params: "tit", min: 2, result: 't', call: func(args []Value) (Value, error) {
			fill := " "
			if len(args) > 2 {
				fill = args[2].S
			}
			text, err := pad(args[0].S, args[1].N, fill, true)
			return NewText(text), err
		}},
		"rpad": {params: "tit", min: 2, result: 't', call: func(args []Value) (Value, error) {
			fill := " "
			if len(args) > 2 {
				fill = args[2].S
			}
			text, err := pad(args[0].S, args[1].N, fill, false)
			return NewText(text), err
		}},
		"reverse": textFunc("t", 1, func(args []Value) string {
			runes := []rune(args[0].S)
			for left, right := 0, len(runes)-1; left < right; left, right = left+1, right-1 {
				runes[left], runes[right] = runes[right], runes[left]
			}
			return string(runes)
		}),
		"repeat": {params: "ti", min: 2, result: 't', call: func(args []Value) (Value, error) {
			if args[1].N <= 0 {
				return NewText(""), nil
			}
			if int64(len(args[0].S))*args[1].N > maxTextBytes {
				return Value{}, fmt.Errorf("result is too long")
			}
			return NewText(strings.Repeat(args[0].S, int(args[1].N))), nil
		}},
		"md5": textFunc("t", 1, func(args []Value) string {
			sum := md5.Sum([]byte(args[0].S))
			return hex.EncodeToString(sum[:])
		}),
		"initcap": textFunc("t", 1, func(args []Value) string {
			previousLetter := false
			return strings.Map(func(character rune) rune {
				isLetter := unicode.IsLetter(character) || unicode.IsDigit(character)
				defer func() { previousLetter = isLetter }()
				if previousLetter {
					return unicode.ToLower(character)
				}
				return unicode.ToUpper(character)
			}, args[0].S)
		}),
		"regexp_replace": {params: "tttt", min: 3, result: 't', call: regexpReplace},

		"abs": numberFunc(math.Abs, decimal.Decimal.Abs, func(number int64) (int64, error) {
			if number == math.MinInt64 {
				return 0, errIntRange
			}
			return max(number, -number), nil
		}),
		"ceil":  numberFunc(math.Ceil, decimal.Decimal.Ceil, sameInt),
		"floor": numberFunc(math.Floor, decimal.Decimal.Floor, sameInt),
		"sign": numberFunc(func(number float64) float64 {
			return float64(order(number, 0))
		}, func(number decimal.Decimal) decimal.Decimal { return decimal.NewFromInt(int64(number.Sign())) }, func(number int64) (int64, error) {
			return int64(order(number, 0)), nil
		}),
		"round": {params: "ni", min: 1, result: '0', call: func(args []Value) (Value, error) {
			digits := int64(0)
			if len(args) > 1 {
				digits = args[1].N
			}
			return roundTo(args[0], digits, false)
		}},
		"trunc": {params: "ni", min: 1, result: '0', call: func(args []Value) (Value, error) {
			digits := int64(0)
			if len(args) > 1 {
				digits = args[1].N
			}
			return roundTo(args[0], digits, true)
		}},
		"sqrt":  domain("the square root", func(number float64) bool { return number >= 0 }, math.Sqrt),
		"cbrt":  floatFunc("f", 1, func(args []float64) (float64, error) { return math.Cbrt(args[0]), nil }),
		"exp":   floatFunc("f", 1, func(args []float64) (float64, error) { return math.Exp(args[0]), nil }),
		"ln":    domain("the logarithm", positive, math.Log),
		"log10": domain("the logarithm", positive, math.Log10),
		"log2":  domain("the logarithm", positive, math.Log2),
		"log": floatFunc("ff", 1, func(args []float64) (float64, error) {
			for _, number := range args {
				if number <= 0 {
					return 0, fmt.Errorf("cannot take the logarithm of %v", number)
				}
			}
			if len(args) == 1 {
				return math.Log10(args[0]), nil
			}
			return math.Log(args[1]) / math.Log(args[0]), nil
		}),
		"power":    floatFunc("ff", 2, func(args []float64) (float64, error) { return math.Pow(args[0], args[1]), nil }),
		"pi":       floatFunc("", 0, func([]float64) (float64, error) { return math.Pi, nil }),
		"random":   {result: 'f', volatile: true, call: func([]Value) (Value, error) { return NewFloat(rand.Float64()), nil }},
		"greatest": extreme(true),
		"least":    extreme(false),

		"date_trunc": {params: "td", min: 2, result: '1', call: func(args []Value) (Value, error) {
			micros, err := truncateTime(args[0].S, args[1].micros())
			if args[1].K == Date {
				micros = floorDiv(micros, microsPerDay)
			}
			return Value{K: args[1].K, N: micros}, err
		}},
		"date_part": {params: "ta", min: 2, result: 'f', call: func(args []Value) (Value, error) {
			if !args[1].K.temporal() && args[1].K != Interval && args[1].K != Time {
				converted, err := Cast(args[1], Timestamp)
				if err != nil {
					return Value{}, err
				}
				args[1] = converted
			}
			part, err := datePart(args[0].S, args[1])
			return NewFloat(part), err
		}},
		"date_diff": {params: "tdd", min: 3, result: 'i', call: func(args []Value) (Value, error) {
			difference, err := dateDiff(args[0].S, args[1].micros(), args[2].micros())
			return NewInt(difference), err
		}},
		"to_timestamp": {params: "f", min: 1, result: 'Z', call: func(args []Value) (Value, error) {
			return Value{K: TimestampTZ, N: int64(math.Round(args[0].Float() * 1e6))}, nil
		}},
		"make_date": {params: "iii", min: 3, result: 'D', call: func(args []Value) (Value, error) {
			day := time.Date(int(args[0].N), time.Month(args[1].N), int(args[2].N), 0, 0, 0, 0, time.UTC)
			if day.Year() != int(args[0].N) || int64(day.Month()) != args[1].N || int64(day.Day()) != args[2].N {
				return Value{}, fmt.Errorf("date out of range: %d-%d-%d", args[0].N, args[1].N, args[2].N)
			}
			return Value{K: Date, N: floorDiv(day.UnixMicro(), microsPerDay)}, nil
		}},
		"to_char": textFunc("dt", 2, func(args []Value) string { return toChar(time.UnixMicro(args[0].micros()).UTC(), args[1].S) }),

		"json_get": {params: "ja", min: 2, result: 'j', call: func(args []Value) (Value, error) {
			if found, exists := jsonGet(args[0].X, args[1]); exists {
				return NewJSON(found), nil
			}
			return Value{}, nil
		}},
		"json_get_text": {params: "ja", min: 2, result: 't', call: func(args []Value) (Value, error) {
			found, _ := jsonGet(args[0].X, args[1])
			return jsonText(found), nil
		}},
		"json_extract_path": {params: "jt", min: 1, variadic: true, result: 'j', call: func(args []Value) (Value, error) {
			if found, exists := jsonPath(args); exists {
				return NewJSON(found), nil
			}
			return Value{}, nil
		}},
		"json_extract_path_text": {params: "jt", min: 1, variadic: true, result: 't', call: func(args []Value) (Value, error) {
			found, _ := jsonPath(args)
			return jsonText(found), nil
		}},
		"json_array_length": {params: "j", min: 1, result: 'i', call: func(args []Value) (Value, error) {
			if list, isList := args[0].X.([]any); isList {
				return NewInt(int64(len(list))), nil
			}
			return Value{}, fmt.Errorf("the value is not a JSON array")
		}},
		"json_typeof": textFunc("j", 1, func(args []Value) string {
			switch args[0].X.(type) {
			case nil:
				return "null"
			case bool:
				return "boolean"
			case string:
				return "string"
			case []any:
				return "array"
			case map[string]any:
				return "object"
			}
			return "number"
		}),
		"to_json": {params: "a", min: 1, result: 'j', call: func(args []Value) (Value, error) { return NewJSON(toJSON(args[0])), nil }},
	}
	for alias, name := range map[string]string{
		"char_length": "length", "character_length": "length", "btrim": "trim", "substr": "substring", "ceiling": "ceil", "pow": "power",
		"datediff": "date_diff", "jsonb_array_length": "json_array_length", "jsonb_typeof": "json_typeof", "to_jsonb": "to_json",
		"jsonb_extract_path": "json_extract_path", "jsonb_extract_path_text": "json_extract_path_text", "position": "strpos",
	} {
		scalarFuncs[alias] = scalarFuncs[name]
	}
}

func init() {
	scalarFuncs["||"] = textFunc("aa", 2, func(args []Value) string { return args[0].String() + args[1].String() })
}

// ToJSON is a value as JSON data (numbers keep their digits).
func ToJSON(value Value) any { return toJSON(value) }
