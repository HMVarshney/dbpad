SELECT t.ts, q.price
FROM trades t ASOF
         JOIN quotes q ON t.sym = q.sym AND t.ts >= q.ts;
