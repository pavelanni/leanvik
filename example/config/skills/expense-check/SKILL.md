---
name: expense-check
description: >
  How to check a list of expenses against the company's rules, and how to write the report.
  Use it whenever somebody asks to check expenses.
---

# Check expenses

1. Read `references/limits.md` in the folder of this skill. It has the rules. Never guess a limit.
2. Look at the first lines of the file to see its columns.
3. Check every rule for all rows with `awk` or other commands, not in your head. Some rules need a total of
   several rows.
4. Write the report as described below.

## Report

- The first line is `# Expense check`.
- Then a table with the columns Date, Employee, Rule, Amount and Limit. It has one row for each problem,
  sorted by date.
- The last line has the number of problems and the number of expenses that you checked.
- List only problems. An amount that is exactly at the limit is fine.

In your answer, name the problems in one or two sentences.
