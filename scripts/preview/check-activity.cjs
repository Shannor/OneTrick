const activeStatuses = ['queued', 'in_progress', 'waiting', 'pending', 'requested'];

module.exports = async function checkActivity(github, core, repository, workflow, title, branch) {
  const pullRequests = await github.paginate(github.rest.pulls.list, {
    ...repository, head: `${repository.owner}:${branch}`, base: 'main', state: 'open',
  });
  const fullName = `${repository.owner}/${repository.repo}`.toLowerCase();
  const labeled = pullRequests.some(pr =>
    pr.head.repo?.full_name.toLowerCase() === fullName &&
    pr.head.ref === branch && pr.labels.some(label => label.name === 'preview'),
  );
  if (labeled) {
    await core.summary.addRaw(`Keeping shared resources because ${repository.repo} has an active preview PR.\n`).write();
    return;
  }

  const runs = await Promise.all(activeStatuses.map(status =>
    github.paginate(github.rest.actions.listWorkflowRuns, {
      ...repository, workflow_id: workflow, status,
    }),
  ));
  const deploying = runs.flat().some(run => {
    if (run.display_title?.startsWith(title)) return run.display_title === title + branch;
    // Older manual runs did not identify the target branch in their title.
    return run.head_branch === branch || run.event === 'workflow_dispatch';
  });
  if (deploying) {
    await core.summary.addRaw(`Keeping shared resources because ${repository.repo} has a pending or running preview deployment.\n`).write();
    return;
  }
  core.setOutput('unused', 'true');
};
