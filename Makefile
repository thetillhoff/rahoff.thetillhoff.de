IMAGE := rahoff:local
POSTGRES_IMAGE := postgres:17-alpine

.PHONY: up down test invite

KUBECONFIG_HYDRA ?= $(HOME)/code/infra/pulumi/kubeconfig

# The tests need a Postgres server: start a throwaway one on port 55432, run vet and tests, stop it.
test:
	docker run -d --rm --name rahoff-test-pg -e POSTGRES_PASSWORD=test --tmpfs /var/lib/postgresql/data -p 127.0.0.1:55432:5432 $(POSTGRES_IMAGE) >/dev/null
	@until docker exec rahoff-test-pg pg_isready -h 127.0.0.1 -U postgres -q; do sleep 0.5; done
	cd server && export TEST_DATABASE_URL='postgres://postgres:test@127.0.0.1:55432/postgres?sslmode=disable' CGO_ENABLED=0; go vet -tags nodynamic ./... && go test -tags nodynamic ./...; status=$$?; \
	  docker stop rahoff-test-pg >/dev/null; exit $$status

# Build the image and run it with a Postgres container on http://localhost:8080 (plain http: no IP_HASH_KEY needed).
up:
	docker build -t $(IMAGE) .
	docker network create rahoff-net 2>/dev/null || true
	docker volume create rahoff-pgdata
	docker run --rm -d --name rahoff-pg --network rahoff-net -e POSTGRES_PASSWORD=dev -e POSTGRES_DB=rahoff -v rahoff-pgdata:/var/lib/postgresql/data:z $(POSTGRES_IMAGE)
	@until docker exec rahoff-pg pg_isready -h 127.0.0.1 -U postgres -q; do sleep 0.5; done
	docker run --rm -d --name rahoff --network rahoff-net -p 8080:8080 -e ADDR=:8080 -e ORIGIN=http://localhost:8080 -e DATABASE_URL="postgres://postgres:dev@rahoff-pg:5432/rahoff?sslmode=disable" $(IMAGE)
	@echo "http://localhost:8080"

down:
	docker stop rahoff rahoff-pg 2>/dev/null || true

# Print a one-time invite link from the cluster: make invite NAME=Rainer
invite:
	@test -n "$$NAME" || { echo 'usage: make invite NAME=<name>'; exit 1; }
	kubectl exec deploy/rahoff -n rahoff --context=admin@hydra --kubeconfig=$(KUBECONFIG_HYDRA) -- /rahoff invite "$$NAME"
