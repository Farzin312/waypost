package guard

import "regexp"

const (
	sqlPart = `(?:"[^"]+"|[a-z_][a-z0-9_$]*)`
	sqlName = `(` + sqlPart + `(?:\s*\.\s*` + sqlPart + `)?)`
)

var (
	createTable    = regexp.MustCompile(`(?i)\bcreate\s+(?:unlogged\s+)?table\s+(?:if\s+not\s+exists\s+)?` + sqlName)
	alterTable     = regexp.MustCompile(`(?is)\balter\s+table\s+(?:if\s+exists\s+)?(?:only\s+)?` + sqlName + `(?:\s*\*)?\s+(.*)`)
	dropObjects    = regexp.MustCompile(`(?i)\bdrop\s+(table|schema|function|procedure|event\s+trigger)\s+(?:if\s+exists\s+)?(` + sqlName + `(?:\s*,\s*` + sqlName + `)*)`)
	switchRLS      = regexp.MustCompile(`(?i)\b(enable|disable)\s+row\s+level\s+security\b`)
	renameTable    = regexp.MustCompile(`(?i)^rename\s+to\s+` + sqlName)
	moveTable      = regexp.MustCompile(`(?i)^set\s+schema\s+` + sqlName)
	createFunction = regexp.MustCompile(`(?i)\bcreate\s+(?:or\s+replace\s+)?(?:function|procedure)\s+` + sqlName)
	createTrigger  = regexp.MustCompile(`(?is)\bcreate\s+event\s+trigger\s+` + sqlName + `\s.*\bexecute\s+(?:function|procedure)\s+` + sqlName)
	alterTrigger   = regexp.MustCompile(`(?i)\balter\s+event\s+trigger\s+` + sqlName + `\s+(enable|disable)\b`)
	forNewTables   = regexp.MustCompile(`(?i)\breturns\s+event_trigger\b`)
	createSchema   = regexp.MustCompile(`(?i)\bcreate\s+schema\s+(?:if\s+not\s+exists\s+)?` + sqlName)
	searchPath     = regexp.MustCompile(`(?is)^(?:set\s+(?:session\s+|(local)\s+)?search_path\s*(?:=|\bto\b)(.*)|select\s+(?:pg_catalog\s*\.\s*)?set_config\s*\(\s*'search_path'\s*,\s*'([^']*)'\s*,\s*(true)?.*)$`)
	endTransaction = regexp.MustCompile(`(?i)^(?:(?:commit|end|abort)\b|rollback(?:\s+(?:work|transaction))?\s*(?:and\b|$))`)
	startSavepoint = regexp.MustCompile(`(?i)^(?:begin\b|start\s+transaction\b|savepoint\s+` + sqlName + `)`)
	rollbackTo     = regexp.MustCompile(`(?i)^rollback\s+(?:(?:work|transaction)\s+)?to\s+(?:savepoint\s+)?` + sqlName)
	resetPath      = regexp.MustCompile(`(?i)^(?:reset\s+(?:search_path|all)|discard\s+all)\b`)
	executeSQL     = regexp.MustCompile(`(?i)\bexecute\b(\s+(?:function|procedure|on)\b)?`)
	literalSQL     = regexp.MustCompile(`(?s)^'((?:''|[^'])*)'$`)
	dollarTag      = regexp.MustCompile(`^\$\w*\$`)
	sqlString      = regexp.MustCompile(`'((?:''|[^'])*)'`)
	arrayLoop      = regexp.MustCompile(`(?is)\b(?:foreach\s+([a-z_]\w*)\s+in\s+array|for\s+([a-z_]\w*)\s+in\s+select\s+unnest\s*\()\s*\(?\s*array\s*\[([^\]]*)\]`)
	wholeName      = regexp.MustCompile(`(?i)^` + sqlName + `$`)
	sqlCall        = regexp.MustCompile(`(?i)` + sqlName + `\s*\(`)
	assembledName  = regexp.MustCompile(`(?i)\b(?:create\s+(?:unlogged\s+)?|alter\s+)table\s+(?:if\s+(?:not\s+)?exists\s+)?(?:only\s+)?(` + sqlPart + `)\s*\.\s*"?(?:%|$)`)
	assembledTable = regexp.MustCompile(`(?i)\bcreate\s+(?:unlogged\s+)?table\b`)
	leavesPublic   = regexp.MustCompile(`(?i)\bdrop\s+(?:table|schema)\b|\brename\s+to\b|\bset\s+schema\b`)
	sqlWord        = regexp.MustCompile(`[A-Za-z_]\w*`)
	sqlFilter      = regexp.MustCompile(`(?i)\bwhere\b`)
	sqlPattern     = regexp.MustCompile(`(?i)\b(?:like|ilike|similar)\b|~`)
	tableCatalog   = regexp.MustCompile(`(?i)\b(?:pg_tables|pg_class|information_schema\s*\.\s*tables|pg_stat_user_tables)\b`)
	ddlStart       = regexp.MustCompile(`(?i)^(?:create|alter|drop|set|reset|discard|select|with|call|do|begin|start|savepoint|commit|rollback|end|abort)\b`)
	callStart      = regexp.MustCompile(`(?i)^(?:select|with|call)\b`)
)
