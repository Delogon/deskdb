package mcp

// Registry returns every tool of the server. The order here does not matter:
// tools/list sorts by name.
func Registry() []Tool {
	return []Tool{
		listBasesTool(),
		describeBaseTool(),
		queryRecordsTool(),
		getRecordTool(),
		searchTool(),
		aggregateTool(),
		recordHistoryTool(),
		checkExpressionTool(),
		createRecordsTool(),
		updateRecordsTool(),
		undoTool(),
		runSQLTool(),
		deleteRecordsTool(),
		createTableTool(),
		changeFieldsTool(),
		traverseTool(),
		// M8-P10: five page tools
		listBlocksTool(),
		getPageTool(),
		createPageTool(),
		updatePageTool(),
		deletePageTool(),
	}
}
