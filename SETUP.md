# One-time setup

Everything here is manual and happens once. A deploy swaps the image and
nothing else (`cloudbuild.yaml`), so none of this is set by a deploy and a
deploy can never undo it. These are the steps habits.nicocesar.com used; a
self-hoster changes the names.

```sh
export PROJECT_ID=nicocesar-habits
export REGION=us-east4
export SITE=habits                  # habits.nicocesar.com
export REPO=habits                  # github.com/nicocesar/habits
export IMAGE_REPO=habits            # Artifact Registry repo + image (follows the repo)
export APP=habits                   # Cloud Run service
export DOMAIN=${SITE}.nicocesar.com
export SA=${APP}@${PROJECT_ID}.iam.gserviceaccount.com
```

No GCS bucket: this app stores no files. When one is needed it will be
`gs://habits.nicocesar.com`.

## 1. APIs

```sh
gcloud services enable run.googleapis.com cloudbuild.googleapis.com \
  datastore.googleapis.com secretmanager.googleapis.com \
  cloudscheduler.googleapis.com artifactregistry.googleapis.com \
  calendar-json.googleapis.com
```

## 2. Datastore and Artifact Registry

```sh
gcloud firestore databases create --location=${REGION} --type=datastore-mode
gcloud artifacts repositories create ${IMAGE_REPO} --repository-format=docker --location=${REGION}
gcloud artifacts repositories set-cleanup-policies ${IMAGE_REPO} --location=${REGION} \
  --policy=ar-cleanup.json --no-dry-run
```

`ar-cleanup.json` keeps the `buildcache` tag and the 5 newest versions and
deletes the rest after a day; without it every deploy leaves ~0.5 GB of
billed cache behind (rule 18).

## 3. Runtime service account

```sh
gcloud iam service-accounts create ${APP}
gcloud projects add-iam-policy-binding ${PROJECT_ID} \
  --member=serviceAccount:${SA} --role=roles/datastore.user
```

## 4. Secrets

```sh
for s in SESSION_SECRET ADMIN_TOKEN TICK_TOKEN; do
  openssl rand -hex 32 | tr -d '\n' | gcloud secrets create $s --data-file=-
done
# Web Push key (ADR 0004). Rotating it invalidates every subscription.
go run ./cmd/server -gen-vapid | sed -n 's/^VAPID_PRIVATE_KEY=//p' | tr -d '\n' | \
  gcloud secrets create VAPID_PRIVATE_KEY --data-file=-
# gcalkit's refresh-token key: "kid:base64(32 bytes)"; add new keys in front to rotate.
echo -n "k1:$(openssl rand -base64 32)" | gcloud secrets create GCALKIT_TOKEN_KEY --data-file=-
for s in SESSION_SECRET ADMIN_TOKEN TICK_TOKEN VAPID_PRIVATE_KEY GCALKIT_TOKEN_KEY; do
  gcloud secrets add-iam-policy-binding $s \
    --member=serviceAccount:${SA} --role=roles/secretmanager.secretAccessor
done
```

## 5. Cloud Build

```sh
PROJECT_NUMBER=$(gcloud projects describe ${PROJECT_ID} --format='value(projectNumber)')
CB=${PROJECT_NUMBER}-compute@developer.gserviceaccount.com   # the default build SA
gcloud projects add-iam-policy-binding ${PROJECT_ID} --member=serviceAccount:${CB} --role=roles/run.admin
gcloud projects add-iam-policy-binding ${PROJECT_ID} --member=serviceAccount:${CB} --role=roles/artifactregistry.writer
gcloud projects add-iam-policy-binding ${PROJECT_ID} --member=serviceAccount:${CB} --role=roles/logging.logWriter
gcloud iam service-accounts add-iam-policy-binding ${SA} --member=serviceAccount:${CB} --role=roles/iam.serviceAccountUser
```

Then connect the GitHub repo (Cloud Build → Repositories, 2nd gen) and create
a push-to-`main` trigger running `cloudbuild.yaml`. After the first build,
expire the source uploads:

```sh
echo '{"rule":[{"action":{"type":"Delete"},"condition":{"age":7}}]}' > /tmp/lc.json
gcloud storage buckets update gs://${PROJECT_ID}_cloudbuild --lifecycle-file=/tmp/lc.json
```

## 6. First deploy and service settings

The first `services update` creates the service with default settings, so this
one `run deploy` sets everything the service needs:

```sh
make deploy   # builds, pushes, and (current gcloud) creates the service with defaults
gcloud run deploy ${APP} --region=${REGION} \
  --image=${REGION}-docker.pkg.dev/${PROJECT_ID}/${IMAGE_REPO}/${IMAGE_REPO}:$(git rev-parse --short HEAD) \
  --service-account=${SA} --allow-unauthenticated \
  --cpu-throttling --min-instances=0 --max-instances=3 --timeout=900 --memory=256Mi \
  --set-env-vars=STORAGE=datastore,GOOGLE_CLOUD_PROJECT=${PROJECT_ID},VAPID_SUBJECT=https://${DOMAIN} \
  --update-secrets=SESSION_SECRET=SESSION_SECRET:latest,ADMIN_TOKEN=ADMIN_TOKEN:latest,TICK_TOKEN=TICK_TOKEN:latest,VAPID_PRIVATE_KEY=VAPID_PRIVATE_KEY:latest,GCALKIT_TOKEN_KEY=GCALKIT_TOKEN_KEY:latest

export RUN_URL=$(gcloud run services describe ${APP} --region=${REGION} --format='value(status.url)')
gcloud run services update ${APP} --region=${REGION} --update-env-vars=WORK_URL=${RUN_URL}
```

`--timeout=900` covers gcalkit's dispatched work (10-minute ceiling plus its
lease slack). `--cpu-throttling` with `WORK_URL` is the stack's pairing
(rule 6–7): no CPU between requests, work held inside a request.

## 7. The Tick

```sh
gcloud scheduler jobs create http Tick --location=${REGION} \
  --schedule="0,15,30,45 * * * *" --time-zone=Etc/UTC \
  --uri="${RUN_URL}/tick" --http-method=POST \
  --headers="Authorization=Bearer $(gcloud secrets versions access latest --secret=TICK_TOKEN)" \
  --attempt-deadline=180s
```

The admin page shows the last pass and warns when there has never been one.

## 8. Domain

```sh
gcloud beta run domain-mappings create --service=${APP} --domain=${DOMAIN} --region=${REGION}
```

CNAME `habits` → `ghs.googlehosted.com` in the nicocesar.com zone; the
certificate provisions itself (15–60 minutes).

## 9. Google Calendar (optional)

In the console for `${PROJECT_ID}`:

1. **Google Auth Platform → Branding/Audience:** an External app in Testing; add yourself (and up to 100 people) as test users.
2. **Data access:** `openid`, `email`, `https://www.googleapis.com/auth/calendar.app.created`, `https://www.googleapis.com/auth/calendar.events.readonly`, `https://www.googleapis.com/auth/calendar.calendarlist.readonly`.
3. **Clients:** a Web application client with redirect URIs `https://${DOMAIN}/gcal/callback` and `http://localhost:8080/gcal/callback`.

```sh
echo -n "<client-id>"     | gcloud secrets create GOOGLE_CLIENT_ID --data-file=-
echo -n "<client-secret>" | gcloud secrets create GOOGLE_CLIENT_SECRET --data-file=-
for s in GOOGLE_CLIENT_ID GOOGLE_CLIENT_SECRET; do
  gcloud secrets add-iam-policy-binding $s --member=serviceAccount:${SA} --role=roles/secretmanager.secretAccessor
done
gcloud run services update ${APP} --region=${REGION} \
  --update-secrets=GOOGLE_CLIENT_ID=GOOGLE_CLIENT_ID:latest,GOOGLE_CLIENT_SECRET=GOOGLE_CLIENT_SECRET:latest
```

Without these the app runs with Calendar off and says so.

## 10. First admin

Sign up on the site, then:

```sh
curl -X POST -H "Authorization: Bearer $(gcloud secrets versions access latest --secret=ADMIN_TOKEN)" \
  https://${DOMAIN}/admin/users/<username>/admin
```
