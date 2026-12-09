# Backend branch preview setup

OneTrick can deploy a private Cloud Run backend and its named Firestore sandbox on demand. You can start a preview from a PR or from the Actions tab.

The workflow and deploy tooling run from `main`. The build job has no Google credentials. A required reviewer must approve the `preview-deploy` environment after reviewing the exact commit shown in the build summary. Each service can read the shared manifest-only database and read and write its own sandbox.

PR events run the credential-free **Preview PR deploy request** or **Preview PR cleanup request** workflow. The receiving workflow on `main` reads the request job and current PR through GitHub's API before proceeding. Forks and skipped requests are ignored. A deployment rechecks the approved commit and label before authenticating to Google Cloud.

## One-time GitHub setup

1. Create a GitHub Actions environment named `preview-deploy`, require at least one reviewer, and restrict deployments to `main`. Protect `main` and require review for workflow and preview-tool changes.
2. Create a Workload Identity Federation provider for `Shannor/OneTrick`. Restrict its attribute condition to this repository, the `refs/heads/main` ref, and `.github/workflows/backend-preview.yml`; grant only the workflow's deploy service account `roles/iam.workloadIdentityUser`. Do not create or store a service-account key in GitHub.
3. Configure these variables on the `preview-deploy` environment:

   | Variable | Purpose |
   | --- | --- |
   | `PREVIEW_WORKLOAD_IDENTITY_PROVIDER` | Full WIF provider resource name (`projects/.../providers/...`) |
   | `PREVIEW_DEPLOY_SERVICE_ACCOUNT` | Dedicated workflow identity; not the Cloud Run runtime identity |
   | `PREVIEW_PROJECT_ID` | Project with the shared named manifest-only database and the named preview databases |
   | `PREVIEW_REGION` | Cloud Run, Artifact Registry, and new Firestore database location |
   | `PREVIEW_ARTIFACT_REPOSITORY` | Existing Docker Artifact Registry repository |
   | `PREVIEW_SEED_PROJECT_ID` | Project holding the curated fixture database |
   | `PREVIEW_SEED_DATABASE_ID` | Named Firestore database containing synthetic/approved fixtures only |
   | `PREVIEW_SEED_VERSION` | Immutable fixture-set identifier used on the first seed of a sandbox |
   | `PREVIEW_MANIFEST_DATABASE_ID` | Required named shared manifest-only database; cannot be `(default)` or use the `sbx-` preview prefix |
   | `PREVIEW_D2_API_KEY_SECRET` | Secret Manager secret ID for the preview Bungie API key |
   | `PREVIEW_D2_CLIENT_ID_SECRET` | Secret Manager secret ID for the preview Bungie client ID |
   | `PREVIEW_D2_CLIENT_SECRET_SECRET` | Secret Manager secret ID for the preview Bungie client secret |

4. Create three preview-only Bungie secrets in Secret Manager. Keep secret values in Secret Manager and use only their IDs in GitHub variables.
5. Create the Artifact Registry repository before the first run. Enable Firestore in the target project, create the dedicated named database from `PREVIEW_MANIFEST_DATABASE_ID`, and populate it from an approved manifest source. Keep only the manifest collections there, refresh that shared database on an operator-managed schedule, and do not copy manifest data into each preview sandbox. The workflow fails before publishing an image if this named database is missing. Use a curated fixture database in a separate project or otherwise isolated source; never seed from production user data.

For example, with the environment variables from the table set locally, enable the APIs and create the image repository once:

```bash
gcloud services enable run.googleapis.com artifactregistry.googleapis.com firestore.googleapis.com \
  --project="$PREVIEW_PROJECT_ID"
gcloud artifacts repositories create "$PREVIEW_ARTIFACT_REPOSITORY" \
  --repository-format=docker \
  --location="$PREVIEW_REGION" \
  --project="$PREVIEW_PROJECT_ID"
```

## IAM boundaries

Use a custom deploy role and narrowly scoped predefined roles. Grant the workflow writer access to its preview Artifact Registry repository, read-only access to the curated seed database, and read/write access to its branch sandbox. It needs project metadata reads for discovery, Firebase Rules release and ruleset reads for verification, sandbox index reads, and update and IAM access on the exact pre-created Cloud Run service. Provision preview services, databases, rules, and indexes as an operator so the workflow can use scoped access in a shared project.

### Prepare the named sandbox

From a trusted checkout of `main`, create the branch's dedicated database and publish the checked-in rules and indexes. Use the same full branch name that you will pass to the workflow. Run the create command only when provisioning a new sandbox.

```bash
slug="$(go run ./scripts/preview name --branch "$BRANCH")"
sandbox_db="sbx-$slug"
gcloud firestore databases create --project="$PREVIEW_PROJECT_ID" \
  --database="$sandbox_db" --location="$PREVIEW_REGION" \
  --type=firestore-native --delete-protection

config_dir="$(mktemp -d)"
cp firestore.rules firestore.indexes.json "$config_dir/"
jq -n --arg db "$sandbox_db" \
  '{firestore: [{database: $db, rules: "firestore.rules", indexes: "firestore.indexes.json"}]}' \
  > "$config_dir/firebase.json"
(
  cd "$config_dir"
  npx --yes firebase-tools deploy --only firestore \
    --project "$PREVIEW_PROJECT_ID" --non-interactive --config firebase.json
)
```

Confirm the release name ends in `/releases/cloud.firestore/$sandbox_db`. Repeat the Firebase deploy whenever the checked-in rules or indexes change.

### Provision each branch's runtime account

An operator provisions a distinct runtime account before the first deployment of a branch. The CLI derives the account from the full branch name and checks that it exists before pushing the image. Use the branch-specific account even if two branches point to the same commit. Remove any legacy shared runtime account's Firestore grants before redeploying a preview that used it.

Run these commands from the trusted repository checkout with the environment variables from the table and `BRANCH` set.

```bash
slug="$(go run ./scripts/preview name --branch "$BRANCH")"
account_id="$(go run ./scripts/preview name --branch "$BRANCH" --runtime-account)"
account="$account_id@$PREVIEW_PROJECT_ID.iam.gserviceaccount.com"
sandbox_db="sbx-$slug"

gcloud iam service-accounts create "$account_id" --project="$PREVIEW_PROJECT_ID"
gcloud iam service-accounts add-iam-policy-binding "$account" \
  --project="$PREVIEW_PROJECT_ID" \
  --member="serviceAccount:$PREVIEW_DEPLOY_SERVICE_ACCOUNT" \
  --role=roles/iam.serviceAccountUser

gcloud projects add-iam-policy-binding "$PREVIEW_PROJECT_ID" \
  --member="serviceAccount:$account" \
  --role=roles/datastore.user \
  --condition="title=BranchSandboxOnly,expression=resource.name == \"projects/$PREVIEW_PROJECT_ID/databases/$sandbox_db\""
gcloud projects add-iam-policy-binding "$PREVIEW_PROJECT_ID" \
  --member="serviceAccount:$account" \
  --role=roles/datastore.viewer \
  --condition="title=SharedManifestOnly,expression=resource.name == \"projects/$PREVIEW_PROJECT_ID/databases/$PREVIEW_MANIFEST_DATABASE_ID\""

for secret in "$PREVIEW_D2_API_KEY_SECRET" "$PREVIEW_D2_CLIENT_ID_SECRET" "$PREVIEW_D2_CLIENT_SECRET_SECRET"; do
  gcloud secrets add-iam-policy-binding "$secret" \
    --project="$PREVIEW_PROJECT_ID" \
    --member="serviceAccount:$account" \
    --role=roles/secretmanager.secretAccessor
done
```

Use the exact database resource name for both Firestore grants. The shared manifest database must contain only Destiny manifest collections. Check for inherited or project-wide grants and confirm the runtime account can read the manifest, can read and write its own sandbox, and is denied access to production `(default)` and other branch sandboxes. Check this through the Firestore API or client library, where Firestore database IAM conditions apply. [Firestore database IAM](https://docs.cloud.google.com/firestore/native/docs/manage-databases#configure_per-database_access_permissions)

Grant `roles/run.invoker` on the preview service to the operators who smoke-test it. The workflow enables the Invoker IAM check and verifies the deployed service and its IAM policy before publishing a URL. [Cloud Run access control](https://docs.cloud.google.com/run/docs/securing/managing-access)

## Run and verify

1. Add the `preview` label to a same-repository PR targeting `main`. Each push while the label remains requests a fresh deployment with its own approval. For manual deployment, select **Backend preview** from the Actions tab, choose `main` as the workflow ref, and enter the full branch name.
2. Inspect the built commit SHA in the build job summary and approve only after reviewing that exact source revision. After approval, a PR deployment checks that the PR is open, still has the label, and still points to the approved commit. The deploy job verifies the rules and indexes, seeds the sandbox with a retry marker, and deploys the digest reported by its image push. The service scales to zero and is capped at two instances.
3. Use an authenticated operator identity to proxy the private Cloud Run service, call a known read-only backend endpoint, and confirm the latest revision is ready and logs show the expected sandbox database. Do not make the service public for smoke testing.

After Cloud Run passes its access checks, the workflow summary lists the private API URL, service, Firestore database, and commit. For a labeled PR, each successful deployment updates the same PR comment with those details.

### Request a paired UI preview

Once OneTrickUI's `preview.yml` accepts `pair_backend`, install a dedicated GitHub App on `Shannor/OneTrickUI` with Actions write access. In the backend's `preview-deploy` environment, store its private key in the `PREVIEW_UI_APP_PRIVATE_KEY` secret, then set its client ID in the `PREVIEW_UI_APP_CLIENT_ID` variable to enable dispatch.

Provision the branch's UI service and runtime account using the UI preview runbook. Grant that runtime account Cloud Run Invoker on the matching backend. After a verified backend deployment, the summary and PR comment link to the requested UI workflow. Approve the UI candidate separately and open the IAP sign-in link from its workflow summary. A UI dispatch failure is reported in the backend summary and leaves the verified backend available.

The service name is `onetrick-<slug>` and its Firestore database is `sbx-<slug>`. The slug uses a bounded normalized branch name plus a stable hash, so long names are limited and similarly named branches do not share resources.

## Tear down a branch preview

Closing a same-repository PR with the `preview` label or removing that label requests cleanup. OneTrickUI forwards its requests to the same backend workflow. To request cleanup manually, run **Preview cleanup** from `main` with the full branch name. Leave `destroy` off to list the exact resources, or select it to request deletion.

The `preview-cleanup` job requires approval. It checks both repositories for an open, labeled PR or pending preview deployment for that branch. If either repository is still using the preview, the workflow keeps the UI, backend, and sandbox together. If a deployment blocks cleanup, dispatch it again after the deployment ends. Reviewers should coordinate manual preview use before approving a destroy.

The cleanup checks each service's branch-specific runtime account, deletes the UI first, and deletes Firestore only after both services are absent. It targets the exact branch database and uses its current etag. If deletion fails after disabling delete protection, the workflow attempts to restore protection on that same database. Rerun cleanup after addressing a failure. A service provisioned with a placeholder account must be inspected by the operator before removal.

### Configure cleanup

1. Create the backend GitHub environment `preview-cleanup`, restrict it to `main`, and require a reviewer. Copy the preview project, region, seed project/database, and manifest database variables from `preview-deploy`.
2. Configure `PREVIEW_WORKLOAD_IDENTITY_PROVIDER` for the backend repository, `main`, and `.github/workflows/preview-cleanup.yml`. Use a dedicated `PREVIEW_CLEANUP_SERVICE_ACCOUNT` that can read the inventories and remove only the provisioned preview services and sandbox databases. Keep Cloud Run and database deletion permissions off the deploy account.
3. Install a GitHub App on OneTrickUI with Actions read and Pull requests read permissions. Put its client ID in `PREVIEW_UI_APP_CLIENT_ID` and its private key in the `PREVIEW_UI_APP_PRIVATE_KEY` secret in the backend cleanup environment. Configure the UI relay according to the UI preview runbook.

Review and remove branch runtime identities, IAM grants, and per-branch UI session secrets separately when they are no longer needed. Use the Artifact Registry cleanup policy for old preview images.

## Report orphaned previews

**Preview orphan report** runs Mondays at 04:17 UTC and supports manual dispatch from `main`. Its job summary lists preview groups whose newest resource is older than seven days. The report uses Cloud Run revision creation time and Firestore database metadata timestamps. A preview label or a pending or running deploy in either repository keeps the entire group off the candidate list. The summary flags groups with unverified ownership or age.

Configure the report before its first run.

1. Create the `preview-reaper` environment and restrict it to `main`. Set `PREVIEW_PROJECT_ID`, `PREVIEW_REGION`, `PREVIEW_SEED_PROJECT_ID`, `PREVIEW_SEED_DATABASE_ID`, and `PREVIEW_MANIFEST_DATABASE_ID` to the same values as in `preview-cleanup`.
2. Set `PREVIEW_UI_APP_CLIENT_ID` and `PREVIEW_UI_APP_PRIVATE_KEY` for the UI Observer App. The App installation needs Actions read and Pull requests read on OneTrickUI.
3. Set `PREVIEW_WORKLOAD_IDENTITY_PROVIDER` and `PREVIEW_REAPER_SERVICE_ACCOUNT` for a dedicated report identity. Restrict federation to the backend repository, `main`, the `preview-reaper` environment, and `.github/workflows/preview-reaper.yml`. Grant the account `resourcemanager.projects.get`, `run.services.list`, `run.revisions.list`, and `datastore.databases.list` in the preview project.

Review each candidate and confirm its full branch name before requesting deletion through **Preview cleanup**. That workflow requires reviewer approval and checks both repositories for activity again before deleting resources.

## Preview profiles

The `preview-fixtures-v2` dataset covers three stages of a player's history. After signing in through a branch preview's IAP link, open these paths on the preview UI.

| Profile | Example path | What to check |
| --- | --- | --- |
| Preview Guardian | `/profile/preview-smoke-user/c/2305843009000000001/sessions` | One Hunter, zero sessions, and no saved loadouts. |
| Preview Regular | `/profile/preview-regular/c/2305843009000000011/sessions` | Two characters and two sessions across the account. The Hunter has a solo session. The Warlock at `/profile/preview-regular/c/2305843009000000012/sessions` shares a Trials session with the veteran. |
| Preview Veteran | `/profile/preview-veteran/c/2305843009000000021/sessions/preview-veteran-trials` | Three characters with saved loadouts and history. The Hunter has the most activity, with solo and fireteam sessions, two loadouts, and Competitive rank tracking in `preview-veteran-competitive`. Open the Trials session's Loadouts and Metrics tabs for the shared match data. Select a match on the Games tab to see the scoreboard and tracked loadouts. |

The preview UI signs in as Preview Guardian by default (`PREVIEW_DEV_USER_ID=preview-smoke-user`). In the updated UI, open the **Preview** badge and choose a fixture under **Test as** to switch owner views within the same IAP session. Locally, use `/action/dev-login?userId=<fixture-user-id>&redirectTo=<example-path>`.

Every saved loadout has enough matches to appear with the default character home and Loadouts filters. The dataset contains synthetic identities, sessions, and match stats. The seed includes each match's report and scoreboard. For example, open `/profile/preview-veteran/c/2305843009000000021/sessions/preview-veteran-trials/activities/900000000200` to see the first Trials match.

### Publish the fixture source

Create a dedicated named Firestore database called `preview-fixtures-v2` in the configured seed project. Run the seeder with Application Default Credentials authorized for that database. The seeder writes the dataset in one batch and uses the same document IDs on retries.

```bash
go run ./scripts/preview_fixtures \
  -project "$PREVIEW_SEED_PROJECT_ID" -database preview-fixtures-v2
```

For a local dry run, set `FIRESTORE_EMULATOR_HOST=localhost:8081` and pass a local project such as `demo-onetrick-ot81`.

Grant the preview deploy identity read access to the new fixture database. Wait for the deploy tooling that preserves completed seed markers to reach `main`. Let active deploys finish and retry any incomplete seed with its original source and version before changing the shared defaults.

Set `PREVIEW_SEED_DATABASE_ID` and `PREVIEW_SEED_VERSION` to `preview-fixtures-v2` in `preview-deploy`. Mirror the source project and database in `preview-cleanup` and `preview-reaper`. Verify a new branch sandbox receives v2 and redeploy an existing branch sandbox to verify it keeps its original completed marker and data. The deploy workflow reads the completed marker before connecting to the fixture source. To try v2 for a branch that already has an older completed seed, provision a fresh sandbox for a new preview branch.
