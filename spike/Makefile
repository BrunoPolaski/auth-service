PG_NAME := spike-oidc-pg
PG_PORT := 54329
export DATABASE_URL := postgres://postgres:spike@localhost:$(PG_PORT)/postgres?sslmode=disable

.PHONY: test pg-up pg-down

test: pg-up
	cd fosite && go test ./... ; s1=$$?; \
	cd ../zitadel-oidc && go test ./... ; s2=$$?; \
	docker stop $(PG_NAME) >/dev/null; \
	exit $$((s1 + s2))

pg-up:
	docker run --rm -d --name $(PG_NAME) -e POSTGRES_PASSWORD=spike -p $(PG_PORT):5432 postgres:16 >/dev/null
	until docker exec $(PG_NAME) pg_isready -U postgres -h localhost >/dev/null 2>&1; do sleep 1; done
	sleep 1
	docker exec -i $(PG_NAME) psql -U postgres -v ON_ERROR_STOP=1 < schema.sql
	docker exec -i $(PG_NAME) psql -U postgres -v ON_ERROR_STOP=1 < seed.sql

pg-down:
	docker stop $(PG_NAME)
