.PHONY: run demo test vapid tick build docker deploy deploy-preflight

DEV_ENV = SESSION_SECRET=dev-secret TICK_TOKEN=dev-tick ADMIN_TOKEN=dev-admin STORAGE=fs DATA_DIR=./data

# Local development: filesystem store in ./data, no cloud credentials.
# Reminders need VAPID_PRIVATE_KEY (make vapid); Calendar needs Google
# credentials, or use `make demo`.
run:
	$(DEV_ENV) go run ./cmd/server

# The same with an in-process fake Google, so Calendar works offline.
demo:
	$(DEV_ENV) FAKE_GOOGLE=1 go run ./cmd/server

test:
	go vet ./... && go test ./...

# A new VAPID key pair for Web Push.
vapid:
	@go run ./cmd/server -gen-vapid

# What Cloud Scheduler does every 15 minutes, against the local server.
tick:
	curl -s -X POST -H "Authorization: Bearer dev-tick" localhost:8080/tick; echo

build:
	go build ./...

docker:
	docker buildx build -t habits .

# Refuse to upload anything credential-shaped to Cloud Build.
deploy-preflight:
	@found=$$(gcloud meta list-files-for-upload | grep -iE '(^|/)\.env($$|\.)|(^|/)client_secret|credential[^/]*\.json$$|-key\.json$$|(^|/)(sa|token)\.json$$|\.(pem|p12)$$|(^|/)id_rsa|^(data|\.claude)/'); \
	if [ -n "$$found" ]; then \
		echo "deploy-preflight: refusing to upload these to Cloud Build:" >&2; \
		echo "$$found" | sed 's/^/  /' >&2; \
		exit 1; \
	fi

# Manual deploy. Normally a push to main deploys via the trigger; don't
# run this right after a push (it duplicates the trigger's build).
deploy: deploy-preflight
	gcloud builds submit --config cloudbuild.yaml \
		--substitutions=SHORT_SHA=$$(git rev-parse --short HEAD),_BUILT_AT=$$(date -u +%Y-%m-%dT%H:%M:%SZ),_COMMITTED_AT=$$(TZ=UTC git log -1 --date=format-local:%Y-%m-%dT%H:%M:%SZ --format=%cd)
