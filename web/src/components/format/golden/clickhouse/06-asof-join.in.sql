select t.ts, q.price from trades t asof join quotes q on t.sym = q.sym and t.ts >= q.ts;
