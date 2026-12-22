package sqlsplit

import (
	"reflect"
	"testing"
)

func parameterNames(parameters []Parameter) []string {
	var names []string
	for _, parameter := range parameters {
		names = append(names, parameter.Name+"|"+parameter.Type)
	}
	return names
}

func TestParameters(t *testing.T) {
	testCases := []struct {
		name      string
		statement string
		dialect   Dialect
		expected  []string
	}{
		{"pg named", "select * from t where a = :brand_id and b = :day", Postgres, []string{"brand_id|", "day|"}},
		{"pg cast ignored", "select '1'::int, x::text from t where y = :value", Postgres, []string{"value|"}},
		{"pg in string ignored", "select ':nope' , :yes", Postgres, []string{"yes|"}},
		{"pg in comment ignored", "select 1 -- :nope\n, :yes", Postgres, []string{"yes|"}},
		{"pg array slice digit ignored", "select arr[1:2] from t", Postgres, nil},
		{"pg dollar quote ignored", "select $$ :nope $$, :yes", Postgres, []string{"yes|"}},
		{"ch native", "select * from t where brand_id = {brand_id:UInt32} and d >= {day:Date}", ClickHouse, []string{"brand_id|UInt32", "day|Date"}},
		{"ch nested type", "select {ids:Array(Tuple(UInt8, String))}", ClickHouse, []string{"ids|Array(Tuple(UInt8, String))"}},
		{"ch in string ignored", "select '{a:UInt8}', {b:String}", ClickHouse, []string{"b|String"}},
		{"ch colon not a param", "select map['a:b']", ClickHouse, nil},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := parameterNames(Parameters(testCase.statement, testCase.dialect))
			if !reflect.DeepEqual(actual, testCase.expected) {
				t.Fatalf("got %q, want %q", actual, testCase.expected)
			}
		})
	}
}
