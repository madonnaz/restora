CREATE TABLE orders (id integer PRIMARY KEY, amount integer NOT NULL, created_at timestamptz NOT NULL);
INSERT INTO orders SELECT i, 10*i, CURRENT_TIMESTAMP - interval '1 hour' FROM generate_series(1,100) i;
CREATE TABLE identity_marker (marker integer NOT NULL);
INSERT INTO identity_marker VALUES (42);
