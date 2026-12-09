const activeStatuses = ['queued', 'in_progress', 'waiting', 'pending', 'requested'];

async function listLabeledPulls(github, repository, branch) {
  const pullRequests = await github.paginate(github.rest.pulls.list, {
    ...repository, ...(branch && { head: `${repository.owner}:${branch}` }), base: 'main', state: 'open',
  });
  const fullName = `${repository.owner}/${repository.repo}`.toLowerCase();
  return pullRequests.filter(pr =>
    pr.head.repo?.full_name.toLowerCase() === fullName &&
    pr.labels.some(label => label.name === 'preview'),
  );
}

async function listActiveRuns(github, repository, workflow) {
  const runs = await Promise.all(activeStatuses.map(status =>
    github.paginate(github.rest.actions.listWorkflowRuns, {
      ...repository, workflow_id: workflow, status,
    }),
  ));
  return runs.flat();
}

async function checkActivity(github, core, repository, workflow, title, branch) {
  const pullRequests = await listLabeledPulls(github, repository, branch);
  if (pullRequests.some(pr => pr.head.ref === branch)) {
    await core.summary.addRaw(`Keeping shared resources because ${repository.repo} has an active preview PR.\n`).write();
    return;
  }

  const runs = await listActiveRuns(github, repository, workflow);
  const deploying = runs.some(run => {
    if (run.display_title?.startsWith(title)) return run.display_title === title + branch;
    // Older manual runs did not identify the target branch in their title.
    return run.head_branch === branch || run.event === 'workflow_dispatch';
  });
  if (deploying) {
    await core.summary.addRaw(`Keeping shared resources because ${repository.repo} has a pending or running preview deployment.\n`).write();
    return;
  }
  core.setOutput('unused', 'true');
}

async function activeBranches(github, repository, workflow, title) {
  const branches = new Set();
  for (const run of await listActiveRuns(github, repository, workflow)) {
    if (!run.display_title?.startsWith(title) || run.display_title.length === title.length) {
      throw new Error(`Cannot determine the preview branch for active ${repository.repo} workflow run ${run.id}`);
    }
    branches.add(run.display_title.slice(title.length));
  }
  // Read labels after runs to cover new PR previews whose runs haven't appeared yet.
  for (const pr of await listLabeledPulls(github, repository)) {
    branches.add(pr.head.ref);
  }
  return [...branches];
}

module.exports = checkActivity;
module.exports.activeBranches = activeBranches;
