-- Databases of the services sharing the local Postgres (GUser uses the default
-- database). Runs once, when the volume is created: `task dev:reset` to rerun.
CREATE USER blobster WITH PASSWORD 'blobster';
CREATE DATABASE blobster OWNER blobster;
CREATE USER gotifier WITH PASSWORD 'gotifier';
CREATE DATABASE gotifier OWNER gotifier;
-- @backend:begin
CREATE USER __BACKEND_DB__ WITH PASSWORD '__BACKEND_DB__';
CREATE DATABASE __BACKEND_DB__ OWNER __BACKEND_DB__;
-- @backend:end
