const assert = require('node:assert/strict');
const test = require('node:test');
const { resolveRequest, verifyDeployment } = require('./preview-pr-request.cjs');

const repo = { id: 42 };
const branch = 'feat/ot-77-smoke';
const sha = 'a'.repeat(40);
const pr = {
  number: 7,
  state: 'open',
  head: { repo, ref: branch, sha },
  base: { repo, ref: 'main' },
  labels: [{ name: 'preview' }],
};

function fixture(mode, changes = {}) {
  const candidate = { ...pr, ...changes.pr };
  const associated = changes.associated ?? [];
  const run = {
    event: 'pull_request',
    conclusion: 'success',
    path: `.github/workflows/preview-pr-${mode}.yml`,
    head_repository: repo,
    head_branch: branch,
    head_sha: sha,
    run_attempt: 2,
    id: 44,
    pull_requests: associated,
    ...changes.run,
  };
  const github = {
    rest: {
      actions: { listJobsForWorkflowRunAttempt: 'jobs' },
      pulls: {
        list: 'pulls',
        get: async ({ pull_number }) => {
          assert.equal(pull_number, pr.number);
          return { data: candidate };
        },
      },
    },
    paginate: async (request, options) => {
      if (request === 'jobs') {
        assert.equal(options.run_id, run.id);
        assert.equal(options.attempt_number, run.run_attempt);
        return [{ name: 'Request preview', conclusion: changes.result ?? 'success' }];
      }
      assert.equal(request, 'pulls');
      assert.equal(options.head, `Shannor:${run.head_branch}`);
      assert.equal(options.base, 'main');
      return [candidate];
    },
  };
  const context = {
    repo: { owner: 'Shannor', repo: 'OneTrick' },
    payload: { repository: repo, workflow_run: run },
  };
  return {
    resolve: () => resolveRequest(github, context, mode),
    approve: () => verifyDeployment(github, context, pr.number, sha),
  };
}

test('passes the exact labeled head to deploy and rechecks it after approval', async () => {
  const active = fixture('deploy');
  assert.deepEqual(await active.resolve(), pr);
  assert.equal(await active.approve(), true);
  const stale = fixture('deploy', { pr: { head: { ...pr.head, sha: 'b'.repeat(40) } } });
  assert.equal(await stale.resolve(), undefined);
  assert.equal(await stale.approve(), false);
  assert.equal(await fixture('deploy', { pr: { labels: [] } }).approve(), false);
});

test('ignores fork, skipped, unrelated and unlabeled deploy signals', async () => {
  assert.equal(await fixture('deploy', { run: { head_repository: { id: 3 } } }).resolve(), undefined);
  assert.equal(await fixture('deploy', { result: 'skipped' }).resolve(), undefined);
  assert.equal(await fixture('deploy', { run: { path: '.github/workflows/other.yml' } }).resolve(), undefined);
  assert.equal(await fixture('deploy', { pr: { labels: [] } }).resolve(), undefined);
  assert.equal(await fixture('deploy', { pr: { head: { ...pr.head, repo: { id: 3 } } } }).resolve(), undefined);
});

test('resolves the associated PR when GitHub supplies a synthetic merge SHA', async () => {
  const associated = [{ number: pr.number, head: { sha } }];
  const active = fixture('deploy', { associated, run: { head_sha: 'c'.repeat(40) } });
  assert.deepEqual(await active.resolve(), pr);
  const unrelated = fixture('deploy', { associated, run: { head_branch: 'feat/other' } });
  assert.equal(await unrelated.resolve(), undefined);
});

test('allows cleanup after unlabeled, closed and merged events and preserves relabeled PRs', async () => {
  assert.equal(await fixture('cleanup', { pr: { labels: [] } }).resolve().then(candidate => candidate.number), pr.number);
  assert.equal(await fixture('cleanup', { pr: { state: 'closed' } }).resolve().then(candidate => candidate.number), pr.number);
  assert.equal(await fixture('cleanup').resolve(), undefined);
  const mergeSHA = 'd'.repeat(40);
  const merged = fixture('cleanup', {
    pr: { state: 'closed', merge_commit_sha: mergeSHA, merged_at: '2026-12-08T00:00:00Z' },
    run: { head_sha: mergeSHA },
  });
  assert.equal((await merged.resolve()).number, pr.number);
  const reportedOnMain = fixture('cleanup', {
    pr: { state: 'closed', merge_commit_sha: mergeSHA, merged_at: '2026-12-08T00:00:00Z' },
    associated: [{ number: pr.number, head: { sha } }],
    run: { head_branch: 'main', head_sha: mergeSHA },
  });
  assert.equal((await reportedOnMain.resolve()).number, pr.number);
});
