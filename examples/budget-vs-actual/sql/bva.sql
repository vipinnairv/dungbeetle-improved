-- name: bva_actuals
-- db: erpnext
-- timeout: 2m
SELECT project, account, SUM(debit - credit) AS actual
FROM `tabGL Entry`
WHERE company = ? AND posting_date BETWEEN ? AND ? AND is_cancelled = 0
GROUP BY project, account
ORDER BY project, account;
