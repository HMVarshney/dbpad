package sqlengine

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// column builds a vector from Go values; nil is NULL, dates are written as text.
func column(typ Type, values ...any) *Vector {
	vector := &Vector{T: typ}
	for _, value := range values {
		switch typed := value.(type) {
		case nil:
			vector.appendValue(Value{})
		case int:
			vector.appendValue(NewInt(int64(typed)))
		case float64:
			vector.appendValue(NewFloat(typed))
		case string:
			converted, err := Cast(NewText(typed), typ)
			if err != nil {
				panic(err)
			}
			vector.appendValue(converted)
		}
	}
	return vector
}

func testCatalog() MemoryCatalog {
	columns := []Column{{"id", Int}, {"name", Text}, {"price", Float}, {"qty", Int}, {"day", Date}}
	return MemoryCatalog{
		"t": &MemoryTable{Cols: columns, Batches: []*Batch{
			{N: 3, Cols: []*Vector{column(Int, 1, 2, 3), column(Text, "apple", "banana", "cherry"), column(Float, 1.5, 0.25, 10.0), column(Int, 10, nil, 3), column(Date, "2026-01-01", "2026-01-02", "2026-01-02")}},
			{N: 3, Cols: []*Vector{column(Int, 4, 5, 6), column(Text, nil, "apple", "Banana"), column(Float, 4.0, 2.0, nil), column(Int, 7, 1, 2), column(Date, nil, "2026-01-03", "2026-01-03")}},
		}},
		"u": &MemoryTable{Cols: []Column{{"id", Int}, {"city", Text}}, Batches: []*Batch{
			{N: 4, Cols: []*Vector{column(Int, 1, 2, 2, 7), column(Text, "Pune", "Delhi", "Goa", "Agra")}},
		}},
	}
}

func runSQL(catalog Catalog, statement string, options Options) (string, error) {
	query, err := Prepare(context.Background(), catalog, statement, options)
	if err != nil {
		return "", err
	}
	var rows []string
	err = query.Run(func(batch *Batch) error {
		for row := 0; row < batch.N; row++ {
			cells := make([]string, len(batch.Cols))
			for index, vector := range batch.Cols {
				if value := vector.Output(row); value == nil {
					cells[index] = "NULL"
				} else {
					cells[index] = fmt.Sprint(value)
				}
			}
			rows = append(rows, strings.Join(cells, "|"))
		}
		return nil
	})
	return strings.Join(rows, "; "), err
}

func TestQueries(t *testing.T) {
	cases := []struct{ statement, want string }{
		{`select * from t where id = 3`, `3|cherry|10|3|2026-01-02`},
		{`select count(*), count(qty), sum(qty), min(price), max(name) from t`, `6|5|23|0.25|cherry`},
		{`select name, count(*) c, sum(price) from t group by name order by name nulls first`, `NULL|1|4; Banana|1|NULL; apple|2|3.5; banana|1|0.25; cherry|1|10`},
		{`select avg(qty) from t`, `4.6`},
		{`select id from t order by price desc nulls last limit 2`, `3; 4`},
		{`select t.id, u.city from t join u on t.id = u.id order by 1, 2`, `1|Pune; 2|Delhi; 2|Goa`},
		{`select t.id, u.city from t left join u using (id) where t.id <= 3 order by 1, 2`, `1|Pune; 2|Delhi; 2|Goa; 3|NULL`},
		{`select id, row_number() over (partition by name order by id) rn from t where name is not null order by id`, `1|1; 2|1; 3|1; 5|2; 6|1`},
		{`select lower(name) n, count(*) from t where name ilike '%an%' group by 1 order by 1`, `banana|2`},
		{`select id, case when qty > 5 then 'big' when qty is null then 'none' else 'small' end from t order by id`, `1|big; 2|none; 3|small; 4|big; 5|small; 6|small`},
		{`select id from t where day between '2026-01-02' and '2026-01-03' and price > 1 order by id`, `3; 5`},
		{`with x as (select id, qty * 2 as q from t) select sum(q) from x where id in (1, 3)`, `26`},
		{`select count(distinct name) from t`, `4`},
		{`select id from t where id in (select id from u) order by 1`, `1; 2`},
		{`select 1 + 2 * 3, 7 / 2, 7 % 3, 1.5 + 1, 'a' || 'b', 10 / 4.0`, `7|3|1|2.5|ab|2.5`},
		{`select id from t union select id from u order by 1`, `1; 2; 3; 4; 5; 6; 7`},
		{`select string_agg(name, ',' order by id) from t`, `apple,banana,cherry,apple,Banana`},
		{`select date_trunc('month', day)::date, count(*) from t where day is not null group by 1`, `2026-01-01|5`},
		{`select id, sum(qty) over (order by id) from t order by id`, `1|10; 2|10; 3|13; 4|20; 5|21; 6|23`},
		{`select extract(day from day) from t where id = 5`, `3`},
		{`select * from (select id, price from t) as s where price >= 4 order by 1`, `3|10; 4|4`},
		{`select name from t group by name having count(*) > 1`, `apple`},
		{`select coalesce(name, 'n/a'), nullif(qty, 7) from t where id = 4`, `n/a|NULL`},
		{`select id from t where name like 'a%' order by id desc`, `5; 1`},
		{`select count(*) from t where qty <> 0 and 10 / qty > 2`, `3`},
		{`select id, lag(id) over (order by id), lead(id, 2, 0) over (order by id) from t order by id limit 2`, `1|NULL|3; 2|1|4`},
		{`select max(day) - min(day), min(day) + 1 from t`, `2|2026-01-02`},
		{`select id::text || '-' || upper(name) from t where id = 1`, `1-APPLE`},
		{`select count(*) filter (where price > 1), sum(qty) filter (where name = 'apple') from t`, `4|11`},
		{`values (1, 'a'), (2, 'b') order by 1 desc`, `2|b; 1|a`},
		{`select median(price), round(stddev(price), 2) from t`, `2|3.85`},
		{`select id from t where not (qty > 2) order by id`, `5; 6`},
		{`select name, id from t order by name desc nulls last, id limit 3`, `cherry|3; banana|2; apple|1`},
		{`select exists (select 1 from u where id = 7), (select max(id) from u)`, `true|7`},
		{`select t.* from t where id = 2`, `2|banana|0.25|NULL|2026-01-02`},
		{`select id from t except select id from u order by 1`, `3; 4; 5; 6`},
		{`select '2026-01-01'::date + interval '1 month 2 days'`, `2026-02-03 00:00:00`},
		{`select split_part('a,b,c', ',', 2), length('héllo'), left('hello', 2), substring('hello', 2, 3)`, `b|5|he|ell`},
		{`select '{"a": {"b": [1, 2]}}'::jsonb -> 'a' -> 'b' ->> 1`, `2`},
		{`select count(*) from (select * from t) as dbpad_result where "name" in ('apple', 'cherry')`, `3`},
		{`select "name" as value, count(*) as rows from (select * from t) as dbpad_values group by 1 order by 2 desc, 1 limit 2`, `apple|2; Banana|1`},
		{`select count(*) from t, u where t.id = u.id`, `3`},
		{`select u.city, t.name from t right join u on t.id = u.id order by 1`, `Agra|NULL; Delhi|banana; Goa|banana; Pune|apple`},
		{`select id from t where name::text ilike '%APP%' order by 1 offset 1`, `5`},
		{`select count(*) from t where day >= '2026-01-02T00:00:00Z'`, `4`},
	}
	for _, test := range cases {
		for _, workers := range []int{1, 4} {
			got, err := runSQL(testCatalog(), test.statement, Options{Workers: workers})
			if err != nil {
				t.Errorf("%s\n  failed: %v", test.statement, err)
			} else if got != test.want {
				t.Errorf("%s (workers %d)\n  got  %s\n  want %s", test.statement, workers, got, test.want)
			}
		}
	}
}

func TestErrors(t *testing.T) {
	cases := []struct{ statement, want string }{
		{`select nope from t`, `column "nope" does not exist`},
		{`delete from t`, `read-only`},
		{`select id from t where name = 5`, `cannot use`},
		{`select id from missing`, `does not exist`},
		{`select id, count(*) from t`, `must be in GROUP BY`},
		{`select 1 / 0 from t`, `division by zero`},
		{`select id from t where`, `ends too early`},
		{`select sum(name) from t`, `must be a number`},
	}
	for _, test := range cases {
		if _, err := runSQL(testCatalog(), test.statement, Options{}); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s\n  got error %v\n  want one containing %q", test.statement, err, test.want)
		}
	}
}

func TestRowCapStopsEarly(t *testing.T) {
	got, err := runSQL(testCatalog(), `select id from t`, Options{MaxRows: 4})
	if err != nil || got != "1; 2; 3; 4" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestQuotedTables(t *testing.T) {
	statement := `select extract(epoch from '2026-01-01 00:00:00.5'), trim(both from "x.y") from "a/b.parquet" t join 'c/*.parquet' u on true where (select 1 from "d.e") > 0`
	var names []string
	for _, table := range QuotedTables(statement) {
		names = append(names, statement[table.Start:table.End])
	}
	if got := strings.Join(names, " "); got != `"a/b.parquet" 'c/*.parquet' "d.e"` {
		t.Errorf("got %s", got)
	}
}
