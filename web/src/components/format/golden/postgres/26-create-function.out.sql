CREATE OR REPLACE FUNCTION add_one(x int) RETURNS int AS
$$
BEGIN
    RETURN x + 1;
END;
$$ LANGUAGE plpgsql;
