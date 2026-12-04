// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package sqlfile indexes .sql files, typically schema migrations (Flyway,
// Liquibase SQL, golang-migrate, Rails/Knex/Prisma SQL dumps, plain scripts).
// Each statement becomes a `sql` site whose facts describe what it does to
// the database: index builds, column and constraint changes, bulk writes,
// transactions and timeout settings. The facts are neutral; checks decide
// what is risky (for example an index built without CONCURRENTLY on a live
// table, or a migration that never sets a lock timeout).
package sqlfile

import (
	"regexp"
	"strings"

	"github.com/tomosuai/tomosu/engine/indexer"
)

// Lang is the language name used in scopes.
const Lang = "sql"

// maxFile skips huge data dumps.
const maxFile = 4 << 20

func init() {
	indexer.Register(Lang, func() indexer.Language { return &Indexer{} })
}

// Indexer implements indexer.Language for SQL.
type Indexer struct{}

// Name implements indexer.Language.
func (*Indexer) Name() string { return Lang }

// Extensions implements indexer.Language.
func (*Indexer) Extensions() []string { return []string{".sql"} }

// Close implements indexer.Language.
func (*Indexer) Close() {}

// statement is one SQL statement with its 1-based start and end lines.
type statement struct {
	text          string
	line, endLine int
	col           int
}

// Index implements indexer.Language.
func (*Indexer) Index(p string, src []byte) (indexer.File, error) {
	f := indexer.File{Path: p, Language: Lang, SHA256: indexer.Sum(src)}
	if len(src) > maxFile {
		return f, errTooLarge
	}
	f.Lines = strings.Count(string(src), "\n") + 1
	stmts, unterminated := split(string(src))
	locks, stmtTimeouts := false, false
	inTx := false
	created := map[string]bool{}
	ordinals := map[string]int64{}
	for _, s := range stmts {
		up := upperWords(s.text)
		switch {
		case hasPrefix(up, "BEGIN") || hasPrefix(up, "START TRANSACTION"):
			inTx = true
		case hasPrefix(up, "COMMIT") || hasPrefix(up, "END") || hasPrefix(up, "ROLLBACK"):
			inTx = false
		}
		if setsTimeout(up, "LOCK_TIMEOUT") || strings.Contains(up, "LOCK_WAIT_TIMEOUT") {
			locks = true
		}
		if setsTimeout(up, "STATEMENT_TIMEOUT") || strings.Contains(up, "MAX_EXECUTION_TIME") {
			stmtTimeouts = true
		}
		facts := describe(s.text, up)
		facts["in_transaction"] = inTx && !hasPrefix(up, "BEGIN") && !hasPrefix(up, "START TRANSACTION")
		// A table this file created is empty while the rest of the file runs, so
		// locks, rewrites and validation on it cost nothing. kind_ordinal numbers
		// the statements of each kind on tables that existed before the file, so
		// a check can report a file-wide omission once.
		kind, _ := facts["statement_kind"].(string)
		key := ""
		if t, ok := facts["table"].(string); ok {
			key = tableKey(t)
		}
		newTable := key != "" && created[key]
		facts["table_created_in_file"] = newTable
		facts["kind_ordinal"] = int64(0)
		if kind != "" && !newTable {
			ordinals[kind]++
			facts["kind_ordinal"] = ordinals[kind]
		}
		if kind == "create_table" && key != "" {
			created[key] = true
		}
		f.Sites = append(f.Sites, indexer.Site{Kind: indexer.SiteSQL, Line: s.line, EndLine: s.endLine, Col: s.col, Facts: facts})
	}
	f.Facts = map[string]any{
		"path":                   p,
		"language":               Lang,
		"imports":                []string{},
		"is_test":                indexer.IsTestPath(p),
		"has_main":               false,
		"parse_errors":           int64(unterminated),
		"is_migration":           indexer.IsMigrationPath(p),
		"sets_lock_timeout":      locks,
		"sets_statement_timeout": stmtTimeouts,
		"statements":             int64(len(stmts)),
		"dialect":                dialect(p, src),
	}
	f.ParseErrors = unterminated
	return f, nil
}

var errTooLarge = indexerError("file too large to index")

var (
	dialectDir   = regexp.MustCompile(`(?i)(^|[/_.-])(postgres|postgresql|pg|mysql|mariadb|sqlite3?)([/_.-]|$)`)
	mysqlMarkers = regexp.MustCompile("(?i)\\bAUTO_INCREMENT\\b|\\bENGINE\\s*=|`")
	pgMarkers    = regexp.MustCompile(`(?i)\bCONCURRENTLY\b|\bSERIAL\b|::\w|\bJSONB\b|\bNOT VALID\b|\bplpgsql\b`)
	liteMarkers  = regexp.MustCompile(`(?i)\bAUTOINCREMENT\b|\bPRAGMA\b|\bWITHOUT ROWID\b`)
)

// dialect names the database a SQL file is written for, from its path
// (migrations/mysql/...) or, failing that, from syntax only one database
// uses; "" when it cannot be told. Lock behaviour differs by database: MySQL
// and SQLite build indexes and change tables differently from PostgreSQL.
func dialect(p string, src []byte) string {
	if m := dialectDir.FindStringSubmatch(p); m != nil {
		switch strings.ToLower(m[2]) {
		case "postgres", "postgresql", "pg":
			return "postgres"
		case "mysql", "mariadb":
			return "mysql"
		default:
			return "sqlite"
		}
	}
	switch {
	case pgMarkers.Match(src):
		return "postgres"
	case mysqlMarkers.Match(src):
		return "mysql"
	case liteMarkers.Match(src):
		return "sqlite"
	}
	return ""
}

type indexerError string

func (e indexerError) Error() string { return string(e) }

func hasPrefix(up, p string) bool { return up == p || strings.HasPrefix(up, p+" ") }

func setsTimeout(up, name string) bool {
	return (hasPrefix(up, "SET") || strings.Contains(up, "SET_CONFIG")) && strings.Contains(up, name)
}

var spaces = regexp.MustCompile(`\s+`)

// upperWords collapses whitespace and upper-cases a statement, dropping
// quoted identifiers' quotes so keywords can be matched.
func upperWords(s string) string {
	return strings.ToUpper(strings.TrimSpace(spaces.ReplaceAllString(s, " ")))
}

var (
	reTableAfter   = regexp.MustCompile(`(?i)\b(?:TABLE|ON|INTO|UPDATE|FROM)\s+(?:ONLY\s+)?(?:IF\s+(?:NOT\s+)?EXISTS\s+)?([A-Za-z0-9_."` + "`" + `\[\]]+)`)
	reDefault      = regexp.MustCompile(`(?i)\bDEFAULT\s+([^,\s]+(?:\([^)]*\))?)`)
	addConstraint  = regexp.MustCompile(`\bADD (CONSTRAINT|PRIMARY KEY|FOREIGN KEY|UNIQUE|CHECK|EXCLUDE)\b`)
	addAny         = regexp.MustCompile(`\bADD (IF NOT EXISTS )?[A-Z_"]`)
	reVolatileCall = regexp.MustCompile(`(?i)\b(now|random|gen_random_uuid|uuid_generate_v4|clock_timestamp|current_timestamp|uuid)\s*\(`)
)

// describe returns the neutral facts of one statement.
func describe(text, up string) map[string]any {
	collapsed := strings.TrimSpace(spaces.ReplaceAllString(text, " "))
	facts := map[string]any{
		"text":       indexer.Truncate(collapsed, 300),
		"verb":       firstWord(up),
		"loop_depth": int64(0),
		"in_call":    false,
		"has_where":  strings.Contains(up, " WHERE "),
		"has_limit":  strings.Contains(up, " LIMIT "),
	}
	kind := ""
	switch {
	case hasPrefix(up, "CREATE INDEX") || hasPrefix(up, "CREATE UNIQUE INDEX"):
		kind = "create_index"
		facts["concurrently"] = strings.Contains(up, " CONCURRENTLY ")
		facts["unique"] = hasPrefix(up, "CREATE UNIQUE")
	case hasPrefix(up, "DROP INDEX"):
		kind = "drop_index"
		facts["concurrently"] = strings.Contains(up, " CONCURRENTLY ")
	case hasPrefix(up, "CREATE TABLE"):
		kind = "create_table"
	case hasPrefix(up, "DROP TABLE"):
		kind = "drop_table"
	case hasPrefix(up, "ALTER TABLE"):
		kind = "alter_table"
		var actions []string
		addsConstraint := addConstraint.MatchString(up)
		if strings.Contains(up, " ADD COLUMN ") || (addAny.MatchString(up) && !addsConstraint) {
			actions = append(actions, "add_column")
			facts["not_null"] = strings.Contains(up, " NOT NULL")
			if m := reDefault.FindStringSubmatch(collapsed); m != nil {
				facts["has_default"] = true
				facts["volatile_default"] = reVolatileCall.MatchString(m[1])
			} else {
				facts["has_default"] = false
			}
		}
		if addsConstraint {
			actions = append(actions, "add_constraint")
			facts["not_valid"] = strings.Contains(up, " NOT VALID")
			switch {
			case strings.Contains(up, "FOREIGN KEY"):
				facts["constraint_type"] = "foreign_key"
			case strings.Contains(up, "PRIMARY KEY"):
				facts["constraint_type"] = "primary_key"
			case strings.Contains(up, " UNIQUE"):
				facts["constraint_type"] = "unique"
			case strings.Contains(up, " CHECK"):
				facts["constraint_type"] = "check"
			}
		}
		if strings.Contains(up, " VALIDATE CONSTRAINT ") {
			actions = append(actions, "validate_constraint")
		}
		if strings.Contains(up, " SET NOT NULL") {
			actions = append(actions, "set_not_null")
		}
		if strings.Contains(up, " TYPE ") && strings.Contains(up, " ALTER ") {
			actions = append(actions, "change_type")
		}
		if strings.Contains(up, " DROP COLUMN ") {
			actions = append(actions, "drop_column")
		}
		if strings.Contains(up, " RENAME ") {
			actions = append(actions, "rename")
		}
		if strings.Contains(up, " SET DEFAULT ") {
			actions = append(actions, "set_default")
		}
		facts["actions"] = actions
	case hasPrefix(up, "UPDATE"):
		kind = "update"
	case hasPrefix(up, "DELETE"):
		kind = "delete"
	case hasPrefix(up, "INSERT"):
		kind = "insert"
		facts["from_select"] = strings.Contains(up, " SELECT ")
	case hasPrefix(up, "SET") || strings.Contains(up, "SET_CONFIG"):
		kind = "set"
	case hasPrefix(up, "LOCK TABLE") || hasPrefix(up, "LOCK"):
		kind = "lock"
	case hasPrefix(up, "VACUUM") || hasPrefix(up, "REINDEX") || hasPrefix(up, "CLUSTER"):
		kind = "maintenance"
		facts["concurrently"] = strings.Contains(up, " CONCURRENTLY ")
	}
	if kind != "" {
		facts["statement_kind"] = kind
	}
	if m := reTableAfter.FindStringSubmatch(collapsed); m != nil && kind != "set" {
		facts["table"] = strings.Trim(m[1], "\"`[]")
	}
	return facts
}

// tableKey reduces a table reference to its unquoted, lower-case name without
// schema, so "public"."Survey", public.survey and "Survey" are one table.
func tableKey(t string) string {
	if i := strings.LastIndexByte(t, '.'); i >= 0 {
		t = t[i+1:]
	}
	return strings.ToLower(strings.Trim(t, "\"`[]"))
}

func firstWord(up string) string {
	if i := strings.IndexByte(up, ' '); i > 0 {
		return up[:i]
	}
	return strings.TrimRight(up, ";")
}

// split cuts SQL into statements at semicolons outside strings, quoted
// identifiers, comments and dollar-quoted bodies. It returns how many
// strings or comments were left open (a parse error).
func split(src string) ([]statement, int) {
	var out []statement
	var b strings.Builder
	line, col := 1, 1
	startLine, startCol, endLine := 0, 0, 0
	flush := func() {
		t := strings.TrimSpace(b.String())
		if t != "" {
			out = append(out, statement{text: t, line: startLine, endLine: endLine, col: startCol})
		}
		b.Reset()
		startLine = 0
	}
	open := 0
	for i := 0; i < len(src); {
		c := src[i]
		advance := func(n int) {
			for k := 0; k < n && i < len(src); k++ {
				if src[i] == '\n' {
					line, col = line+1, 1
				} else {
					col++
				}
				i++
			}
		}
		switch {
		case c == '-' && i+1 < len(src) && src[i+1] == '-':
			for i < len(src) && src[i] != '\n' {
				advance(1)
			}
			continue
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				open++
				advance(len(src) - i)
				continue
			}
			advance(end + 4)
			b.WriteByte(' ')
			continue
		}
		if startLine == 0 && !isSpace(c) {
			startLine, startCol = line, col
		}
		switch {
		case c == '\'' || c == '"' || c == '`':
			j := i + 1
			for j < len(src) {
				if src[j] == c {
					if j+1 < len(src) && src[j+1] == c { // doubled quote
						j += 2
						continue
					}
					break
				}
				if src[j] == '\\' && c == '\'' {
					j++
				}
				j++
			}
			if j >= len(src) {
				open++
				j = len(src) - 1
			}
			b.WriteString(src[i : j+1])
			endLine = line + strings.Count(src[i:j+1], "\n")
			advance(j + 1 - i)
		case c == '$':
			if m := dollarTag.FindString(src[i:]); m != "" {
				end := strings.Index(src[i+len(m):], m)
				if end < 0 {
					open++
					b.WriteString(src[i:])
					advance(len(src) - i)
					continue
				}
				n := len(m) + end + len(m)
				b.WriteString(src[i : i+n])
				endLine = line + strings.Count(src[i:i+n], "\n")
				advance(n)
				continue
			}
			b.WriteByte(c)
			advance(1)
		case c == ';':
			endLine = line
			advance(1)
			flush()
		default:
			b.WriteByte(c)
			if !isSpace(c) {
				endLine = line
			}
			advance(1)
		}
	}
	flush()
	return out, open
}

var dollarTag = regexp.MustCompile(`^\$[A-Za-z_]*\$`)

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }
