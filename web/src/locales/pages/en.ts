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

  // M8-P07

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

  // M8-P11

  // M8-P12

  // M8-P13
}

export type PageMessages = typeof en
