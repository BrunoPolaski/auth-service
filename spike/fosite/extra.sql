CREATE TABLE IF NOT EXISTS fosite_sessions (
    kind text NOT NULL,
    signature text NOT NULL,
    request_id text NOT NULL,
    active boolean NOT NULL DEFAULT true,
    data jsonb NOT NULL,
    PRIMARY KEY (kind, signature)
);
CREATE INDEX IF NOT EXISTS fosite_sessions_request_id ON fosite_sessions (request_id);
