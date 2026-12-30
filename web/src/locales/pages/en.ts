// The texts of pages: the blocks and the editor. A catalogue of its own that is
// loaded with a page, because the main catalogues are part of the first load
// (docs/TRANSLATING.md). The German one (de.ts) is typed by this one, so a
// missing key fails the type check.
export const en = {
  // M8-P03
  pageNotAvailable: 'Not available to you',
  pageGone: 'This page does not exist or is not available to you.',
  pageToBase: 'Back to the base',
  pageEmpty: 'This page has no blocks yet.',
  pageBlockBroken: 'This block could not be shown.',
  pageBlockUnknown: 'This kind of block is not available in this version.',
  pageBlockTimeout: 'This block took too long to load.',
  pageBlockRetry: 'Try again',
  pageDrift: 'This block needs attention',
  pageBlockHeading: 'Heading',
  pageBlockText: 'Text',
  pageBlockLinks: 'Links',
  pageBlockGeneric: 'Block',

  // M8-P06
  pageBlockList: 'List',
  pageBlockBoard: 'Board',
  pageBlockRecord: 'Record',
  pageBlockGallery: 'Gallery',
  pageBlockView: 'View',
  pageNoRecords: 'No records yet.',
  pageNoMatch: 'No {table} match.',
  pageNoMatchWith: 'No {table} with {conditions}.',
  pageAnd: ' and ',
  pageContains: 'contains',
  pageNoRecordChosen: 'No record is chosen yet.',
  pageOpenRecord: 'Open record',
  pageFieldsMissing:
    'Parts of this block are missing: a field it names was removed, or you may not see it.',
  pageImageLarge: 'Show {name} large',

  // M8-P07
  pageChartPie: 'Pie',
  pageChartTruncated: 'Only the largest groups are shown.',
  pageChartHidden: 'Groups too small to show are left out.',
  pageChartYes: 'Yes',
  pageChartNo: 'No',
  pageMetricOver: 'over {value}',
  pageMetricAbout: 'about {value}',
  pageMetricHidden: 'Too few records to show',
  pageMetricNoValue: 'No value',
  pageMetricPreviousDay: 'previous day',
  pageMetricPreviousWeek: 'previous week',
  pageMetricPreviousMonth: 'previous month',
  pageMetricPreviousQuarter: 'previous quarter',
  pageMetricPreviousYear: 'previous year',
  pageMetricComparison: 'Comparison',

  // M8-P08
  pageBlockForm: 'Form',
  pageBlockFilter: 'Filter',
  pageFilterAny: 'Any',
  pageFilterMe: 'Me',
  pageFilterYes: 'Yes',
  pageFilterNo: 'No',
  pageFilterSeveral: 'Several',
  pageFilterSearch: 'Search',
  pageFilterDate: 'Dates',
  pageFilterPerson: 'Person',
  pageFilterRecord: 'Record',
  pageFilterCheckbox: 'Checked',
  pageFilterChoice: 'Choice',
  pageFilterFrom: 'From',
  pageFilterTo: 'To',
  pageFilterClear: 'Clear {name}',
  pageRangeToday: 'Today',
  pageRangeWeek: 'Last 7 days',
  pageRangeMonth: 'Last 30 days',
  pageRangeThisMonth: 'This month',
  pageRangeLastMonth: 'Last month',
  pageRangeYear: 'This year',
  pageRangeCustom: 'Custom',
  pageFormSubmit: 'Add record',
  pageFormDone: 'Record added.',
  pageFormReadOnly: 'You cannot add records here.',
  pageFormRemove: 'Remove {name}',

  // M8-P09
  buttonConfirm: '“{label}”: do you really want to do this?',
  buttonNoWrite: 'You may not change these records.',
  buttonUnavailable: 'This button uses something that is not available to you.',
  buttonReadOnly: 'You may not change a field that this button sets.',
  buttonBadValue: 'A value this button sets no longer fits its field.',
  buttonBadAutomation: 'The automation of this button is not set up for it.',
  buttonAutomationOff: 'The automation of this button is turned off.',
  buttonSelectRecord: 'Select a record first.',
  buttonChooseValue: 'Choose a value for “{name}” first.',
  buttonWorking: 'Working…',
  buttonQueued: 'Queued…',
  buttonRunning: 'Running…',
  buttonDone: 'Done.',
  buttonStillRunning: 'Still running. It finishes in the background.',
  buttonFailed: 'Failed: {message}',
  buttonRuns: 'Runs the automation “{name}” of {owner}.',

  // M8-N02
  pageBlockTotals: 'Totals',
  totalsField: 'Field',
  totalsTotal: 'Total',
  totalsPerUnit: 'Per unit',
  totalsReference: 'Of reference',
  totalsOther: 'Other fields',
  totalsOf: 'of {amount}',
  totalsPart: '{name}, part {part} of 2',
  totalsNoValue: 'No value',
  totalsMissing: {
    one: '{count} of {lines} lines has no value',
    other: '{count} of {lines} lines have no value',
  },
  totalsSkipped: {
    one: '{count} of {lines} lines is not counted: it has no amount or no linked record.',
    other: '{count} of {lines} lines are not counted: they have no amount or no linked record.',
  },
  totalsDivided: 'Divided by {name}: {value}',
  totalsNoDivisor: 'No amounts per unit: {name} has no value above 0.',
  totalsNoRecord: 'Choose a record to see its totals.',
  totalsNoLines: 'This record has no lines yet.',
  totalsNoFields: 'There are no numbers to add up.',
  totalsSearch: 'Search the fields',
  totalsNoMatch: 'No field matches.',
  totalsFound: { one: '{count} field', other: '{count} fields' },
  totalsShowEmpty: { one: 'Show {count} hidden field', other: 'Show {count} hidden fields' },
  totalsHideEmpty: 'Hide empty fields',

  // M8-P11

  // M8-P12

  // M8-P13
}

export type PageMessages = typeof en
