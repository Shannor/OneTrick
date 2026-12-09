const assert = require('node:assert/strict');
const test = require('node:test');
const checkActivity = require('./check-activity.cjs');
const { activeBranches } = checkActivity;

const repo = { owner: 'Shannor', repo: 'OneTrickUI' };
const workflow = 'preview.yml';
const title = 'UI preview for ';

function activitySource(runsByStatus, pulls = []) {
  return {
    rest: { pulls: { list: 'pulls' }, actions: { listWorkflowRuns: 'runs' } },
    async paginate(method, options) {
      assert.equal(options.repo, repo.repo);
      if (method === 'pulls') {
        assert.equal(options.base, 'main');
        assert.equal(options.state, 'open');
        return pulls;
      }
      assert.equal(options.workflow_id, workflow);
      return runsByStatus[options.status] ?? [];
    },
  };
}

test('reports labeled same-repo branches and all pending deployment branches', async () => {
  const pulls = [
    { head: { ref: 'labeled', repo: { full_name: 'Shannor/OneTrickUI' } }, labels: [{ name: 'preview' }] },
    { head: { ref: 'fork', repo: { full_name: 'Other/OneTrickUI' } }, labels: [{ name: 'preview' }] },
    { head: { ref: 'unlabeled', repo: { full_name: 'Shannor/OneTrickUI' } }, labels: [] },
  ];
  const runs = {
    queued: [{ display_title: title + 'queued' }],
    in_progress: [{ display_title: title + 'running' }],
    waiting: [{ display_title: title + 'labeled' }],
    pending: [{ display_title: title + 'pending' }],
    requested: [{ display_title: title + 'requested' }],
  };
  assert.deepEqual(new Set(await activeBranches(activitySource(runs, pulls), repo, workflow, title)),
    new Set(['queued', 'running', 'labeled', 'pending', 'requested']));
});

test('blocks orphan reporting when an active deployment branch is unknown', async () => {
  const github = activitySource({ waiting: [{ id: 42, display_title: 'Unknown title', event: 'workflow_dispatch' }] });
  await assert.rejects(activeBranches(github, repo, workflow, title), /Cannot determine.*42/);

  // The existing cleanup caller must still retain resources for an ambiguous manual deploy.
  const summary = { addRaw: message => ({ write: async () => assert.match(message, /keeping shared resources/i) }) };
  const core = { summary, setOutput: () => assert.fail('cleanup should not mark the branch unused') };
  await checkActivity(github, core, repo, workflow, title, 'some-branch');
});
