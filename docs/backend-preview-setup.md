# Backend branch preview setup

OneTrick can deploy a private Cloud Run backend and its named Firestore sandbox on demand. You can start a preview from a PR or from the Actions tab.

The workflow and deploy tooling run from `main`. The build job has no Google credentials. A required reviewer must approve the `preview-deploy` environment after reviewing the exact commit shown in the build summary. Each service can read the shared manifest-only database and read and write its own sandbox.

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
   | `PREVIEW_SEED_VERSION` | Immutable fixture-set identifier; change only when intentionally replacing fixture data |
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

Once OneTrickUI's `preview.yml` accepts `pair_backend`, install a dedicated GitHub App on `Shannor/OneTrickUI` with Actions write access. In the backend's `preview-deploy` environment, set the `PREVIEW_UI_APP_ID` variable and the `PREVIEW_UI_APP_PRIVATE_KEY` secret. Add the variable after setting the secret to enable dispatch.

Provision the branch's UI service and runtime account using the UI preview runbook. Grant that runtime account Cloud Run Invoker on the matching backend. After a verified backend deployment, the summary and PR comment link to the requested UI workflow. Approve the UI candidate separately and open the IAP sign-in link from its workflow summary. A UI dispatch failure is reported in the backend summary and leaves the verified backend available.

The service name is `onetrick-<slug>` and its Firestore database is `sbx-<slug>`. The slug uses a bounded normalized branch name plus a stable hash, so long names are limited and similarly named branches do not share resources.

## Cost and manual cleanup

Cloud Run scales to zero and caps at two instances, but its named Firestore database and Artifact Registry images remain billable. Configure Artifact Registry cleanup for old `onetrick` preview images and review the sandbox database inventory regularly. This initial milestone intentionally has no automated teardown or stale-preview reaper.

To remove one preview, derive its exact service/database names from the deploy job's step summary, then:

1. Delete the `onetrick-<slug>` Cloud Run service.
2. Confirm no paired UI or other preview still uses `sbx-<slug>`.
3. Disable Firestore database delete protection, then delete only that named database. Never target `(default)`.
4. Remove the exact sandbox and manifest grants, the secret grants, and the branch runtime service account.
5. Remove the branch image only after confirming that no other preview uses its digest.

The sandbox provisioning command enables Firestore database deletion protection. Keep that protection until the explicit cleanup step.
