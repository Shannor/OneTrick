# Backend branch preview setup

This is the first OT-77 backend milestone. It adds a manually dispatched OneTrick preview; it does not yet add PR-label deploys, UI pairing, shared-resource teardown, preview login links, or the orphan reaper.

The workflow must be dispatched from `main`. Its `branch` input selects a branch in this repository to build. The build job has no Google credentials; after it publishes the exact source commit to the job summary, a required reviewer must approve the `preview-deploy` environment before the image can be pushed or deployed. Review the branch and commit as trusted code: the service reads one shared, named manifest-only database, never production `(default)`.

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
   | `PREVIEW_RUNTIME_SERVICE_ACCOUNT` | Dedicated identity attached to each preview Cloud Run service |
   | `PREVIEW_MANIFEST_DATABASE_ID` | Required named shared manifest-only database; cannot be `(default)` or use the `sbx-` preview prefix |
   | `PREVIEW_D2_API_KEY_SECRET` | Secret Manager secret ID for the preview Bungie API key |
   | `PREVIEW_D2_CLIENT_ID_SECRET` | Secret Manager secret ID for the preview Bungie client ID |
   | `PREVIEW_D2_CLIENT_SECRET_SECRET` | Secret Manager secret ID for the preview Bungie client secret |

4. Create the three preview Bungie secrets in Secret Manager. Give the runtime service account `roles/secretmanager.secretAccessor` on only those secrets. Do not reuse production credentials or put secret values in GitHub variables, workflow summaries, or PR comments.
5. Create the Artifact Registry repository before the first run. Enable Firestore in the target project, create one named database for shared Destiny manifest data, and populate it once from an approved manifest source. Keep only the manifest collections there, refresh that shared database on an operator-managed schedule, and do not copy manifest data into each preview sandbox. The workflow fails before publishing an image if this named database is missing. Use a curated fixture database in a separate project or otherwise isolated source; never seed from production user data.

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

Use a custom deploy role and narrowly scoped predefined roles rather than project Owner/Editor. The workflow identity needs to push to the one preview Artifact Registry repository, create/describe only the preview services and named databases, deploy the Firestore rules/index configuration, and act as the configured runtime service account. It also needs read-only access to the curated seed database and write access to branch sandbox databases for the seeder. Where the required API permissions are not available at a resource level, keep this automation identity on a dedicated preview project and document the residual project scope.

Use IAM Conditions for Firestore data access. The runtime identity should have `roles/datastore.user` only when `resource.name` matches the preview database prefix, such as `resource.name.startsWith("projects/PROJECT_ID/databases/sbx-")`, and `roles/datastore.viewer` only for the exact shared manifest database, such as `projects/PROJECT_ID/databases/MANIFEST_DATABASE_ID`. Do not grant the runtime identity access to production `(default)`; remove inherited or project-wide grants that would allow it to read or write that database, then verify access is denied as well as confirming the named manifest database is readable. Grant the workflow identity `roles/datastore.viewer` only on the exact curated source database and condition its target write permission on the `sbx-` database prefix. Verify the effective principal and database resource name in audit logs before broadening a denied permission.

The preview service is deployed with unauthenticated invocation disabled, `min=0`, and `max=2`. It reads and writes app data in a branch-derived `sbx-<slug>` database; all previews read manifests from the same configured named database. Firestore rules and indexes are applied to the named sandbox only. The sync tool skips manifest collections and uses a completion marker: failed partial seeds can be retried, while a completed seed is left unchanged on redeploy.

Grant `roles/run.invoker` to the operator identities that need to smoke-test the private service; do not grant `allUsers`.

## Run and verify

1. From the Actions tab, select **Backend preview**, choose `main` as the workflow ref, and provide an existing backend branch as the `branch` input.
2. Inspect the built commit SHA in the build job summary and approve only after reviewing that exact source revision. The deploy job prints the preview URL, branch slug, and database ID; it never prints secret values.
3. Use an authenticated operator identity to proxy the private Cloud Run service, call a known read-only backend endpoint, and confirm the latest revision is ready and logs show the expected sandbox database. Do not make the service public for smoke testing.

The service name is `onetrick-<slug>` and its Firestore database is `sbx-<slug>`. The slug uses a bounded normalized branch name plus a stable hash, so long names are limited and similarly named branches do not share resources.

## Cost and manual cleanup

Cloud Run scales to zero and caps at two instances, but its named Firestore database and Artifact Registry images remain billable. Configure Artifact Registry cleanup for old `onetrick` preview images and review the sandbox database inventory regularly. This initial milestone intentionally has no automated teardown or stale-preview reaper.

To remove one preview, derive its exact service/database names from the deploy job's step summary, then:

1. Delete the `onetrick-<slug>` Cloud Run service.
2. Confirm no paired UI or other preview still uses `sbx-<slug>`.
3. Disable Firestore database delete protection, then delete only that named database. Never target `(default)`.
4. Remove its preview image when no longer needed; do not delete the shared Artifact Registry repository or fixture database.

The Cloud Firestore database deletion protection is enabled when the workflow creates a sandbox. Keep that protection until the explicit cleanup step.