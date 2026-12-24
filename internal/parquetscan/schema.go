package parquetscan

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"strings"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/deprecated"
	"github.com/parquet-go/parquet-go/format"
	"github.com/shopspring/decimal"

	"dbpad/internal/sqlengine"
)

type kind uint8

const (
	kindBool kind = iota
	kindInt32
	kindUint32
	kindInt64
	kindUint64
	kindDate
	kindTime
	kindTimestamp
	kindInt96
	kindFloat
	kindDouble
	kindText
	kindBytes
	kindUUID
	kindDecimalInt
	kindDecimalBytes
	kindFloat16
	kindNested
)

// columnSpec says how one top-level column of a file becomes engine values.
type columnSpec struct {
	name  string
	typ   sqlengine.Type
	kind  kind
	scale int32
	// multiply, divide: the stored time unit to microseconds
	multiply, divide int64
	leaf             int // index among the file's leaf columns (flat columns)
	column           *parquet.Column
}

func timeFactors(unit string) (multiply, divide int64) {
	switch unit = strings.ToLower(unit); {
	case strings.Contains(unit, "milli"):
		return 1000, 1
	case strings.Contains(unit, "nano"):
		return 1, 1000
	}
	return 1, 1
}

func specOf(column *parquet.Column) columnSpec {
	spec := columnSpec{name: column.Name(), column: column, multiply: 1, divide: 1}
	if !column.Leaf() || column.MaxRepetitionLevel() > 0 {
		spec.kind, spec.typ = kindNested, sqlengine.JSON
		return spec
	}
	spec.leaf = column.Index()
	return specOfType(column.Type(), spec)
}

// specOfType fills in how a leaf's stored type is converted.
func specOfType(typ parquet.Type, spec columnSpec) columnSpec {
	physical := typ.Kind()
	switch physical {
	case parquet.Boolean:
		spec.kind, spec.typ = kindBool, sqlengine.Bool
	case parquet.Int32:
		spec.kind, spec.typ = kindInt32, sqlengine.Int
	case parquet.Int64:
		spec.kind, spec.typ = kindInt64, sqlengine.Int
	case parquet.Int96:
		spec.kind, spec.typ = kindInt96, sqlengine.Timestamp
	case parquet.Float:
		spec.kind, spec.typ = kindFloat, sqlengine.Float
	case parquet.Double:
		spec.kind, spec.typ = kindDouble, sqlengine.Float
	case parquet.ByteArray:
		spec.kind, spec.typ = kindText, sqlengine.Text
	default:
		spec.kind, spec.typ = kindBytes, sqlengine.Bytes
	}
	integer := physical == parquet.Int32 || physical == parquet.Int64
	if logical := typ.LogicalType(); logical != nil && logical.Value != nil {
		switch value := logical.Value.(type) {
		case *format.DateType:
			spec.kind, spec.typ = kindDate, sqlengine.Date
		case *format.TimeType:
			spec.kind, spec.typ = kindTime, sqlengine.Time
			spec.multiply, spec.divide = timeFactors(value.Unit.String())
		case *format.TimestampType:
			spec.kind, spec.typ = kindTimestamp, sqlengine.Timestamp
			if value.IsAdjustedToUTC {
				spec.typ = sqlengine.TimestampTZ
			}
			spec.multiply, spec.divide = timeFactors(value.Unit.String())
		case *format.DecimalType:
			spec.typ, spec.scale = sqlengine.Decimal, value.Scale
			if spec.kind = kindDecimalBytes; integer {
				spec.kind = kindDecimalInt
			}
		case *format.IntType:
			if !value.IsSigned && physical == parquet.Int32 {
				spec.kind = kindUint32
			} else if !value.IsSigned && value.BitWidth == 64 {
				spec.kind, spec.typ = kindUint64, sqlengine.Decimal
			}
		case *format.UUIDType:
			spec.kind, spec.typ = kindUUID, sqlengine.Text
		case *format.Float16Type:
			spec.kind, spec.typ = kindFloat16, sqlengine.Float
		}
		return spec
	}
	// files from old writers only carry the older annotation
	if converted := typ.ConvertedType(); converted != nil {
		switch *converted {
		case deprecated.Date:
			spec.kind, spec.typ = kindDate, sqlengine.Date
		case deprecated.TimeMillis:
			spec.kind, spec.typ, spec.multiply = kindTime, sqlengine.Time, 1000
		case deprecated.TimeMicros:
			spec.kind, spec.typ = kindTime, sqlengine.Time
		case deprecated.TimestampMillis:
			spec.kind, spec.typ, spec.multiply = kindTimestamp, sqlengine.TimestampTZ, 1000
		case deprecated.TimestampMicros:
			spec.kind, spec.typ = kindTimestamp, sqlengine.TimestampTZ
		case deprecated.Uint8, deprecated.Uint16, deprecated.Uint32:
			spec.kind = kindUint32
		case deprecated.Uint64:
			spec.kind, spec.typ = kindUint64, sqlengine.Decimal
		}
	}
	return spec
}

// julianEpoch is the Julian day number of 1970-01-01.
const julianEpoch = 2440588

func floorDiv(value, divisor int64) int64 {
	quotient := value / divisor
	if value%divisor < 0 {
		quotient--
	}
	return quotient
}

func (spec *columnSpec) micros(stored int64) int64 {
	if spec.divide > 1 {
		return floorDiv(stored, spec.divide)
	}
	return stored * spec.multiply
}

func formatUUID(raw []byte) string {
	if len(raw) != 16 {
		return hex.EncodeToString(raw)
	}
	text := hex.EncodeToString(raw)
	return text[0:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:32]
}

// bigEndianDecimal reads a two's complement number.
func bigEndianDecimal(raw []byte, scale int32) decimal.Decimal {
	number := new(big.Int).SetBytes(raw)
	if len(raw) > 0 && raw[0]&0x80 != 0 {
		number.Sub(number, new(big.Int).Lsh(big.NewInt(1), uint(8*len(raw))))
	}
	return decimal.NewFromBigInt(number, -scale)
}

func float16(raw []byte) float64 {
	if len(raw) != 2 {
		return math.NaN()
	}
	bits := binary.LittleEndian.Uint16(raw)
	sign, exponent, fraction := 1.0, int(bits>>10&0x1f), float64(bits&0x3ff)
	if bits>>15 != 0 {
		sign = -1
	}
	switch exponent {
	case 0:
		return sign * math.Ldexp(fraction, -24)
	case 31:
		if fraction != 0 {
			return math.NaN()
		}
		return math.Inf(int(sign))
	}
	return sign * math.Ldexp(fraction+1024, exponent-25)
}

// value converts one stored value (not NULL).
func (spec *columnSpec) value(stored parquet.Value) sqlengine.Value {
	switch spec.kind {
	case kindBool:
		return sqlengine.NewBool(stored.Boolean())
	case kindInt32:
		return sqlengine.NewInt(int64(stored.Int32()))
	case kindUint32:
		return sqlengine.NewInt(int64(uint32(stored.Int32())))
	case kindInt64:
		return sqlengine.NewInt(stored.Int64())
	case kindUint64:
		return sqlengine.NewDecimal(decimal.NewFromBigInt(new(big.Int).SetUint64(uint64(stored.Int64())), 0))
	case kindDate:
		return sqlengine.Value{K: sqlengine.Date, N: int64(stored.Int32())}
	case kindTime, kindTimestamp:
		number := stored.Int64()
		if stored.Kind() == parquet.Int32 {
			number = int64(stored.Int32())
		}
		return sqlengine.Value{K: spec.typ, N: spec.micros(number)}
	case kindInt96:
		raw := stored.Int96()
		nanos := int64(uint64(raw[0]) | uint64(raw[1])<<32)
		return sqlengine.Value{K: sqlengine.Timestamp, N: (int64(raw[2])-julianEpoch)*86_400_000_000 + nanos/1000}
	case kindFloat:
		return sqlengine.NewFloat(float64(stored.Float()))
	case kindDouble:
		return sqlengine.NewFloat(stored.Double())
	case kindText:
		return sqlengine.NewText(string(stored.ByteArray()))
	case kindUUID:
		return sqlengine.NewText(formatUUID(stored.ByteArray()))
	case kindDecimalInt:
		number := stored.Int64()
		if stored.Kind() == parquet.Int32 {
			number = int64(stored.Int32())
		}
		return sqlengine.NewDecimal(decimal.New(number, -spec.scale))
	case kindDecimalBytes:
		return sqlengine.NewDecimal(bigEndianDecimal(stored.ByteArray(), spec.scale))
	case kindFloat16:
		return sqlengine.NewFloat(float16(stored.ByteArray()))
	}
	return sqlengine.Value{K: sqlengine.Bytes, S: string(stored.ByteArray())}
}

// jsonValue is a stored value inside a nested column.
func (spec *columnSpec) jsonValue(stored parquet.Value) any {
	return sqlengine.ToJSON(spec.value(stored))
}

func describe(spec columnSpec) string {
	if spec.kind == kindNested {
		return "nested"
	}
	return fmt.Sprintf("%s (%s)", spec.typ, spec.column.Type())
}

// specOfLeaf is specOf for a value inside a nested column, whatever its repetition.
func specOfLeaf(column *parquet.Column) columnSpec {
	spec := columnSpec{name: column.Name(), column: column, multiply: 1, divide: 1, leaf: column.Index()}
	flat := specOfType(column.Type(), spec)
	return flat
}
