CREATE TABLE IF NOT EXISTS auth_requests (
    id text PRIMARY KEY,
    client_id text NOT NULL,
    redirect_uri text NOT NULL,
    scopes text[] NOT NULL,
    state text NOT NULL,
    nonce text NOT NULL,
    code_challenge text NOT NULL,
    code_challenge_method text NOT NULL,
    user_id uuid,
    code text UNIQUE,
    done boolean NOT NULL DEFAULT false,
    auth_time timestamptz
);

CREATE TABLE IF NOT EXISTS refresh_tokens (
    token text PRIMARY KEY,
    request_id text NOT NULL,
    user_id uuid NOT NULL,
    client_id text NOT NULL,
    scopes text[] NOT NULL,
    auth_time timestamptz NOT NULL,
    expires_at timestamptz NOT NULL
);
