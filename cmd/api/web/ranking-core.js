'use strict';

// The server supplies field matches and matched rules for the full window.
function rankCandidates(data, weights) {
  const rows = data.tuning_candidates.map(row => {
    const columnScores = {};
    let points = row.base_points;
    for (const key of ['title', 'description']) {
      const score = row.column_scores[key];
      const contribution = score.total_terms
        ? Math.round(weights[key] * score.matched_terms.length / score.total_terms)
        : 0;
      columnScores[key] = {...score, max_points: weights[key], points: contribution};
      points += contribution;
    }
    for (const ruleID of row.matched_rules) points += data.rules[ruleID-1].points;
    return {...row, column_scores: columnScores, final_points: points};
  });
  rows.sort((a,b) => b.final_points - a.final_points || a.base_rank - b.base_rank);
  return rows.map((row,i) => ({...row, final_rank: i+1}));
}
