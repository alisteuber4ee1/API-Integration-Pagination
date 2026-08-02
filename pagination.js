function fetchAllIssues(fetchPage, since) {
  let page = 1;
  let allIssues = [];
  let hasMore = true;

  while (hasMore) {
    const issues = fetchPage(page, since);
    if (!issues || issues.length === 0) {
      break;
    }

    let filteredIssues = issues;
    if (since) {
      const sinceDate = new Date(since);
      filteredIssues = issues.filter(issue => new Date(issue.updated_at || issue.created_at) >= sinceDate);
      
      if (filteredIssues.length < issues.length) {
        hasMore = false;
      }
    }

    allIssues = allIssues.concat(filteredIssues);

    if (issues.length < 100) {
      hasMore = false;
    } else {
      page++;
    }
  }

  return allIssues;
}