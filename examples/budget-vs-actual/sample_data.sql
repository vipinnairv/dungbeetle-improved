-- Made up data in the layout of ERPNext's GL Entry table, for trying out the example.
DROP TABLE IF EXISTS `tabGL Entry`;
CREATE TABLE `tabGL Entry` (
    name VARCHAR(140) PRIMARY KEY,
    company VARCHAR(140),
    posting_date DATE,
    project VARCHAR(140),
    account VARCHAR(140),
    debit DECIMAL(21,9) NOT NULL DEFAULT 0,
    credit DECIMAL(21,9) NOT NULL DEFAULT 0,
    is_cancelled TINYINT NOT NULL DEFAULT 0
);
INSERT INTO `tabGL Entry` VALUES
    ('GL-001', 'Demo Company', '2026-04-12', 'Project A', 'Travel',       42500.50, 0, 0),
    ('GL-002', 'Demo Company', '2026-05-08', 'Project A', 'Travel',       61250.25, 0, 0),
    ('GL-003', 'Demo Company', '2026-05-20', 'Project A', 'Travel',       0, 3750.75, 0),
    ('GL-004', 'Demo Company', '2026-04-30', 'Project A', 'Consultants', 180000.00, 0, 0),
    ('GL-005', 'Demo Company', '2026-05-31', 'Project A', 'Consultants', 195000.00, 0, 0),
    ('GL-006', 'Demo Company', '2026-04-18', 'Project B', 'Events',       88400.00, 0, 0),
    ('GL-007', 'Demo Company', '2026-05-14', 'Project B', 'Events',       12999.99, 0, 0),
    ('GL-008', 'Demo Company', '2026-05-15', 'Project B', 'Events',       50000.00, 0, 1),
    ('GL-009', 'Other Company', '2026-05-15', 'Project A', 'Travel',     99999.00, 0, 0);
