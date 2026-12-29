CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE users (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email text NOT NULL UNIQUE,
    password_hash text NOT NULL
);

CREATE TABLE applications (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id text NOT NULL UNIQUE,
    redirect_uris text[] NOT NULL,
    allowed_flows text[] NOT NULL,
    permissions text[] NOT NULL
);

CREATE TABLE memberships (
    user_id uuid NOT NULL REFERENCES users(id),
    application_id uuid NOT NULL REFERENCES applications(id),
    permissions text[] NOT NULL,
    PRIMARY KEY (user_id, application_id)
);
