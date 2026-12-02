package main

import (
	"regexp"
	"strconv"
	"strings"
)

type databaseQuery struct {
	Template   string `json:"sql_template"`
	Parameters []any  `json:"parameters"`
	DataGrip   string `json:"datagrip_sql"`
}

var sqlBind = regexp.MustCompile(`\$[1-9][0-9]*`)
var postgresEscape = strings.NewReplacer(`\`, `\\`, "'", "''")

// The template comes from searchSQL, which uses positional binds for all
// dynamic values. The literal version is for copying into a SQL console.
func inspectQuery(statement string, args []any, p searchParams) databaseQuery {
	rendered := sqlBind.ReplaceAllStringFunc(statement, func(bind string) string {
		index, _ := strconv.Atoi(bind[1:])
		if index < 1 || index > len(args) {
			return bind
		}
		switch value := args[index-1].(type) {
		case int:
			return strconv.Itoa(value)
		case float64:
			return strconv.FormatFloat(value, 'g', -1, 64)
		case string:
			return "E'" + postgresEscape.Replace(value) + "'"
		default:
			return bind
		}
	}) + ";"
	if p.Mode == "ann" || p.Mode == "hybrid" {
		rendered = "BEGIN READ ONLY;\nSET LOCAL hnsw.ef_search = " + strconv.Itoa(p.EF) +
			";\nSET LOCAL hnsw.iterative_scan = 'strict_order';\n\n" + rendered + "\n\nCOMMIT;"
	}
	return databaseQuery{Template: statement, Parameters: args, DataGrip: rendered}
}
