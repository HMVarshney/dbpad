SELECT *
FROM events
WHERE id = {id:UInt64}
  AND name = {name:String}
  AND ts > {from:DateTime};
