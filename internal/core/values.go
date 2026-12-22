package core

import (
	"database/sql/driver"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"net"
	"net/netip"
	"reflect"
	"time"
	"unicode/utf8"
)

// maxSafeInteger is the largest integer a JavaScript number holds exactly.
const maxSafeInteger = 1<<53 - 1

var (
	stringerType = reflect.TypeFor[fmt.Stringer]()
	valuerType   = reflect.TypeFor[driver.Valuer]()
)

// NormalizeValue converts a driver value into something that survives JSON
// transport to the UI without losing information: large integers and
// decimals become strings, times become RFC 3339 strings, binary becomes
// text or hex, and containers are normalized recursively. []byte is treated
// as binary (Postgres bytea).
func NormalizeValue(value any) any {
	return normalize(value, true)
}

// NormalizeValueBytesAsNumbers is NormalizeValue for drivers where []uint8 is
// an array of small integers (ClickHouse Array(UInt8)), not binary.
func NormalizeValueBytesAsNumbers(value any) any {
	return normalize(value, false)
}

func normalize(value any, bytesAreBinary bool) any {
	if value == nil {
		return nil
	}
	// ClickHouse returns Nullable columns as pointers. A pointer type also has the String and Value methods of what it
	// points to, and calling one of them through a nil pointer panics.
	if pointer := reflect.ValueOf(value); pointer.Kind() == reflect.Pointer {
		if pointer.IsNil() {
			return nil
		}
		// *big.Float, *net.IPNet, … only have String on the pointer: those go through the switch as they are
		if element := pointer.Elem(); element.CanInterface() && (element.Type().Implements(stringerType) || element.Type().Implements(valuerType)) {
			return normalize(element.Interface(), bytesAreBinary)
		}
	}
	switch typedValue := value.(type) {
	case string:
		if utf8.ValidString(typedValue) {
			return typedValue
		}
		return "\\x" + hex.EncodeToString([]byte(typedValue))
	case bool:
		return typedValue
	case float32:
		if wideValue := float64(typedValue); math.IsNaN(wideValue) || math.IsInf(wideValue, 0) {
			return fmt.Sprint(typedValue)
		}
		return typedValue
	case float64:
		if math.IsNaN(typedValue) || math.IsInf(typedValue, 0) {
			return fmt.Sprint(typedValue)
		}
		return typedValue
	case int, int8, int16, int32, uint8, uint16, uint32:
		return typedValue
	case int64:
		if typedValue > maxSafeInteger || typedValue < -maxSafeInteger {
			return fmt.Sprint(typedValue)
		}
		return typedValue
	case uint64:
		if typedValue > maxSafeInteger {
			return fmt.Sprint(typedValue)
		}
		return typedValue
	case uint:
		if uint64(typedValue) > maxSafeInteger {
			return fmt.Sprint(typedValue)
		}
		return typedValue
	case *big.Int:
		if typedValue == nil {
			return nil
		}
		return typedValue.String()
	case big.Int:
		return typedValue.String()
	case time.Time:
		return typedValue.Format(time.RFC3339Nano)
	case time.Duration:
		return typedValue.String()
	case []byte:
		if !bytesAreBinary {
			return normalizeReflected(reflect.ValueOf(typedValue), bytesAreBinary)
		}
		if utf8.Valid(typedValue) {
			return string(typedValue)
		}
		return "\\x" + hex.EncodeToString(typedValue)
	case [16]byte:
		return formatUUID(typedValue)
	case net.IP:
		return typedValue.String()
	case netip.Addr:
		return typedValue.String()
	case netip.Prefix:
		return typedValue.String()
	case fmt.Stringer:
		return typedValue.String()
	case driver.Valuer:
		driverValue, err := typedValue.Value()
		if err != nil {
			return fmt.Sprintf("<%v>", err)
		}
		return normalize(driverValue, bytesAreBinary)
	case map[string]any:
		normalizedMap := make(map[string]any, len(typedValue))
		for key, element := range typedValue {
			normalizedMap[key] = normalize(element, bytesAreBinary)
		}
		return normalizedMap
	case []any:
		normalizedSlice := make([]any, len(typedValue))
		for index, element := range typedValue {
			normalizedSlice[index] = normalize(element, bytesAreBinary)
		}
		return normalizedSlice
	}
	return normalizeReflected(reflect.ValueOf(value), bytesAreBinary)
}

// normalizeReflected handles pointers, typed slices, arrays, maps and structs
// that the type switch does not name (driver-specific container types).
func normalizeReflected(reflected reflect.Value, bytesAreBinary bool) any {
	switch reflected.Kind() {
	case reflect.Pointer, reflect.Interface:
		if reflected.IsNil() {
			return nil
		}
		return normalize(reflected.Elem().Interface(), bytesAreBinary)
	case reflect.Slice:
		if reflected.IsNil() {
			return nil
		}
		fallthrough
	case reflect.Array:
		normalizedSlice := make([]any, reflected.Len())
		for index := range normalizedSlice {
			normalizedSlice[index] = normalize(reflected.Index(index).Interface(), bytesAreBinary)
		}
		return normalizedSlice
	case reflect.Map:
		if reflected.IsNil() {
			return nil
		}
		normalizedMap := make(map[string]any, reflected.Len())
		iterator := reflected.MapRange()
		for iterator.Next() {
			normalizedMap[fmt.Sprint(normalize(iterator.Key().Interface(), bytesAreBinary))] = normalize(iterator.Value().Interface(), bytesAreBinary)
		}
		return normalizedMap
	case reflect.Struct:
		normalizedStruct := make(map[string]any, reflected.NumField())
		structType := reflected.Type()
		for index := 0; index < reflected.NumField(); index++ {
			field := structType.Field(index)
			if !field.IsExported() {
				continue
			}
			normalizedStruct[field.Name] = normalize(reflected.Field(index).Interface(), bytesAreBinary)
		}
		return normalizedStruct
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return normalize(reflected.Int(), bytesAreBinary)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return normalize(reflected.Uint(), bytesAreBinary)
	case reflect.Float32, reflect.Float64:
		return normalize(reflected.Float(), bytesAreBinary)
	case reflect.String:
		return reflected.String()
	case reflect.Bool:
		return reflected.Bool()
	}
	return fmt.Sprint(reflected.Interface())
}

func formatUUID(uuidBytes [16]byte) string {
	encoded := hex.EncodeToString(uuidBytes[:])
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}

// NormalizeRow normalizes every value of a row in place and returns it.
func NormalizeRow(row []any) []any {
	for index, value := range row {
		row[index] = NormalizeValue(value)
	}
	return row
}
