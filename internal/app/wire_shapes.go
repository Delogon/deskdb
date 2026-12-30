package app

// wireDataShapes builds the modules that deal with the shape and size of
// tables: table health, indexes, partitions, time series, large tables,
// search, retention, conversion and shape detection. The order is the order
// of their dependencies: table health and the advisor first, the time series
// and large-table modules on the partitions, and conversion last.
func (a *App) wireDataShapes(opts Options, module moduleLogger) error {
	for _, step := range []func() error{
		func() error { return a.wireTableHealth(opts, module("tablehealth")) },
		func() error { return a.wireAdvisor(opts, module("advisor")) },
		func() error { return a.wirePartitions(opts) },
		func() error { a.wireTraverse(opts); return nil },
		func() error { return a.wirePgExt(opts, module("pgext")) },
		func() error { a.wireTimeSeries(); return nil },
		func() error { return a.wireLargeTable(opts, module("largetable")) },
		func() error { return a.wireFullText(opts, module("search")) },
		func() error { return a.wireEmbeddings(opts, module("embeddings")) },
		func() error { a.wireIngest(opts); return nil },
		func() error { return a.wireRetention(opts, module("retention")) },
		func() error { return a.wireConvert(opts, module("convert")) },
		func() error { a.wireMeaningSearch(); return nil },
		func() error { return a.wireDetect(opts) },
		func() error { return a.wireChanges() },

		// PC01
		func() error { return a.wirePgConn(opts, module("pgconn")) },

		// PC03
		func() error { return a.wireReadConnections() },

		// PC04
		func() error { return a.wireAppDatabases(opts) },

		// PC07
		func() error { a.Metrics.RegisterPgConnections(opts.Pool); return nil },

		// M8-P01
		func() error { a.wirePages(opts.Pool); return nil },

		// M8-P02
		func() error { a.wirePageData(opts.Pool, module("pages")); return nil },

		// M8-P04
		func() error { a.Automations.SetPages(a.Pages); return nil },

		// M8-P17
		func() error { a.wireRelations(opts); return nil },

		// M8-P18
		func() error { a.wireFieldTypes(opts.Pool); return nil },

		// M8-P19
		func() error { return a.wireAutomationSuggestions(opts, module("automations")) },

		// M8-P20
	} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}
