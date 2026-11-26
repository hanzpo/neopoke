create table cells (
  email text primary key,
  pair_code text unique,
  pair_expires integer,
  secret_hash text,
  url text,
  seen_at integer,
  created_at integer not null
);
