// Resolve a credential-free PR workflow signal using GitHub's own run and PR data.
const signals = {
  deploy: '.github/workflows/preview-pr-deploy.yml',
  cleanup: '.github/workflows/preview-pr-cleanup.yml',
};

function hasPreviewLabel(pr) {
  return pr.labels.some(label => label.name === 'preview');
}

function sameRepoMain(pr, repositoryID) {
  return pr.head.repo?.id === repositoryID &&
    pr.base.repo?.id === repositoryID && pr.base.ref === 'main';
}

async function resolveRequest(github, context, mode) {
  const run = context.payload.workflow_run;
  const repositoryID = context.payload.repository.id;
  if (run.event !== 'pull_request' || run.conclusion !== 'success' ||
      run.path !== signals[mode] || run.head_repository?.id !== repositoryID) return;

  const jobs = await github.paginate(github.rest.actions.listJobsForWorkflowRunAttempt, {
    ...context.repo, run_id: run.id, attempt_number: run.run_attempt,
  });
  if (!jobs.some(job => job.name === 'Request preview' && job.conclusion === 'success')) return;

  const associated = run.pull_requests ?? [];
  const pulls = associated.length
    ? await Promise.all(associated.map(async candidate => {
      const { data } = await github.rest.pulls.get({ ...context.repo, pull_number: candidate.number });
      return data;
    }))
    : await github.paginate(github.rest.pulls.list, {
      ...context.repo, base: 'main', head: `${context.repo.owner}:${run.head_branch}`, state: 'all',
    });
  const pr = pulls.filter(candidate => sameRepoMain(candidate, repositoryID) &&
    (candidate.head.ref === run.head_branch ||
      (mode === 'cleanup' && run.head_branch === 'main' && associated.length > 0 &&
        candidate.merged_at && candidate.merge_commit_sha === run.head_sha)))
    .sort((left, right) => right.number - left.number)[0];
  if (!pr) return;

  const matchesHead = run.head_sha === pr.head.sha ||
    associated.some(candidate => candidate.number === pr.number && candidate.head?.sha === pr.head.sha);
  if (mode === 'deploy') {
    if (!matchesHead || pr.state !== 'open' || !hasPreviewLabel(pr)) return;
  } else {
    const matchedMerge = pr.merged_at && run.head_sha === pr.merge_commit_sha;
    if ((!matchesHead && !matchedMerge) || (pr.state === 'open' && hasPreviewLabel(pr))) return;
  }
  return pr;
}

async function verifyDeployment(github, context, number, sha) {
  const { data: pr } = await github.rest.pulls.get({ ...context.repo, pull_number: Number(number) });
  return sameRepoMain(pr, context.payload.repository.id) &&
    pr.state === 'open' && pr.head.sha === sha && hasPreviewLabel(pr);
}

module.exports = { resolveRequest, verifyDeployment };
