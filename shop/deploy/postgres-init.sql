-- Makes a database and a role for inventory and for payments. The Postgres
-- image runs this once, as the superuser, when it has no data yet. The cluster,
-- "make dev-shop" and the tests all use it.
\set ON_ERROR_STOP on

-- If a statement below failed, Postgres would log all of it, with the password.
SET log_min_error_statement = panic;

-- Read the passwords from the environment, so they are in no file or argument.
\getenv inventory_password INVENTORY_DB_PASSWORD
\getenv payments_password PAYMENTS_DB_PASSWORD

CREATE ROLE inventory LOGIN PASSWORD :'inventory_password';
CREATE ROLE payments LOGIN PASSWORD :'payments_password';
CREATE DATABASE inventory OWNER inventory;
CREATE DATABASE payments OWNER payments;

-- Everyone may connect to every database unless we say otherwise. The owner of
-- a database still can.
REVOKE CONNECT ON DATABASE inventory, payments, postgres, template1 FROM PUBLIC;
