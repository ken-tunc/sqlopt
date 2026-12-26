-- Every supported type, each as a value that is always there, as a value that
-- may be NULL, and as an array.
CREATE EXTENSION citext;
CREATE TYPE mood AS ENUM ('sad', 'so so', 'a "quoted\" one', '', '10%');
CREATE DOMAIN small AS int4 CHECK (VALUE < 1000000);

CREATE TABLE required (
  id int4 NOT NULL,
  a_int2 int2 NOT NULL,
  a_int4 int4 NOT NULL,
  a_int8 int8 NOT NULL,
  a_float4 float4 NOT NULL,
  a_float8 float8 NOT NULL,
  a_bool bool NOT NULL,
  a_text text NOT NULL,
  a_varchar varchar(20) NOT NULL,
  a_char char(3) NOT NULL,
  a_citext citext NOT NULL,
  a_name name NOT NULL,
  a_numeric numeric NOT NULL,
  a_uuid uuid NOT NULL,
  a_timestamptz timestamptz NOT NULL,
  a_timestamp timestamp NOT NULL,
  a_date date NOT NULL,
  a_bytea bytea NOT NULL,
  a_json json NOT NULL,
  a_jsonb jsonb NOT NULL,
  a_mood mood NOT NULL,
  a_small small NOT NULL
);

CREATE TABLE optional (
  id int4 NOT NULL,
  a_int2 int2,
  a_int4 int4,
  a_int8 int8,
  a_float4 float4,
  a_float8 float8,
  a_bool bool,
  a_text text,
  a_varchar varchar(20),
  a_char char(3),
  a_citext citext,
  a_name name,
  a_numeric numeric,
  a_uuid uuid,
  a_timestamptz timestamptz,
  a_timestamp timestamp,
  a_date date,
  a_bytea bytea,
  a_json json,
  a_jsonb jsonb,
  a_mood mood,
  a_small small
);

CREATE TABLE required_lists (
  id int4 NOT NULL,
  a_int2 int2[] NOT NULL,
  a_int4 int4[] NOT NULL,
  a_int8 int8[] NOT NULL,
  a_float4 float4[] NOT NULL,
  a_float8 float8[] NOT NULL,
  a_bool bool[] NOT NULL,
  a_text text[] NOT NULL,
  a_varchar varchar(20)[] NOT NULL,
  a_char char(3)[] NOT NULL,
  a_citext citext[] NOT NULL,
  a_name name[] NOT NULL,
  a_numeric numeric[] NOT NULL,
  a_uuid uuid[] NOT NULL,
  a_mood mood[] NOT NULL,
  a_small small[] NOT NULL
);

CREATE TABLE optional_lists (
  id int4 NOT NULL,
  a_int2 int2[],
  a_int4 int4[],
  a_int8 int8[],
  a_float4 float4[],
  a_float8 float8[],
  a_bool bool[],
  a_text text[],
  a_varchar varchar(20)[],
  a_char char(3)[],
  a_citext citext[],
  a_name name[],
  a_numeric numeric[],
  a_uuid uuid[],
  a_mood mood[],
  a_small small[]
);

-- JSON with a Go type, see "json" in sqlopt.json.
CREATE DOMAIN document AS jsonb CHECK (jsonb_typeof(VALUE) = 'object');
CREATE TABLE documents (
  id int4 PRIMARY KEY,
  a_json json NOT NULL,
  a_jsonb document NOT NULL,
  other_json json,
  other_jsonb jsonb,
  plain jsonb
);
