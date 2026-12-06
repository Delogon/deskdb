package mcp

// Registry returns every tool of the server. Each item that adds tools puts
// its constructor under its own marker, one per line, in its own wave. The
// order here does not matter: tools/list sorts by name.
func Registry() []Tool {
	return []Tool{
		// M6-A03: the first three tools.
		listBasesTool(),
		describeBaseTool(),
		queryRecordsTool(),

		// M6-A06
		getRecordTool(),
		searchTool(),
		aggregateTool(),
		recordHistoryTool(),
		checkExpressionTool(),

		// M6-A07
		createRecordsTool(),
		updateRecordsTool(),
		undoTool(),

		// M6-A15
		runSQLTool(),

		// M6-A16
		deleteRecordsTool(),
		createTableTool(),
		changeFieldsTool(),

		// M7-D05
		traverseTool(),

		// M7-spare-2

		// M7-spare-3

		// M7-spare-4
	}
}
