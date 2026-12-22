CREATE FUNCTION f() RETURNS trigger AS
$body$
BEGIN
    new.updated_at := NOW();
    RETURN new;
END;
$body$ LANGUAGE plpgsql;
