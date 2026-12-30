// The texts of suggestions (relationships, field types, automations). A
// catalogue of its own that is loaded on demand, because the main catalogues are
// part of the first load (docs/TRANSLATING.md). The German one (de.ts) is typed
// by this one, so a missing key fails the type check.
export const en = {
  // M8-P17
  relationImportTitle: 'Columns that name records',
  relationImportColumn:
    '"{column}" matches {target} → {key}: {matched} of {distinct} values ({percent}%).',
  relationImportList: 'The cells are lists, so each item was matched.',
  relationImportExamples: 'Without a record: {values}',
  relationImportAfter:
    'The import keeps the column as it is. Table health then offers to turn it into a link.',
  relationReferenceTitle: '"{field}" looks like a link to {target}',
  relationReferenceBody:
    '{matched} of {distinct} different values ({percent}%) match {target} → {key}.',
  relationReferenceUnmatched: 'Values without a record: {count}.',
  relationLookupTitle: '"{field}" looks like a copy from {link}',
  relationLookupBody: '{equal} of {records} linked records ({percent}%) hold the value of {key}.',
  relationReview: 'Review',
  relationDismiss: 'Dismiss',
  relationLinkTitle: 'Make "{field}" a link to {target}',
  relationLookupDialogTitle: 'Show "{field}" as a lookup of {link} → {key}',
  relationLoading: 'Counting…',
  relationLinkCounts:
    'Values that match a record: {matched}. Without one: {unmatched}. Records that hold such a value: {rows}.',
  relationUnmatchedList: 'Values without one matching record',
  relationMore: 'and {count} more',
  relationPersonal: 'This is personal data, so the values are not shown.',
  relationChoice: 'What about the values without a record?',
  relationCreate: 'Create the missing records in {target} ({count})',
  relationEmpty: 'Leave them empty',
  relationShared: 'A value that several records share stays empty.',
  relationKept:
    'The old values are kept as a field in the trash, "{field} (before conversion)", so you can get them back.',
  relationBackground:
    'This table is large: the change runs in the background, and you can cancel it in the field menu.',
  relationMakeLink: 'Make it a link',
  relationLookupCounts: 'Records that agree: {equal}. That differ: {different}. Empty: {empty}.',
  relationLookupDiffers: 'Where they differ, the value of the linked record is shown from now on.',
  relationLookupSample: '{before} becomes {after}',
  relationNothing: 'nothing',
  relationMakeLookup: 'Show as lookup',
  relationCancel: 'Cancel',
  relationClose: 'Close',

  // M8-P18
  fieldTypeHint: 'Suggested: {type}',
  fieldTypeHintValues: 'Suggested: {type}, {count} values',
  fieldTypeTitle: 'A text field that could have another type',
  fieldTypeBody: 'All {filled} filled values of {records} records fit the type “{type}”.',
  fieldTypeBodyValues:
    'The {filled} filled values of {records} records repeat {count} choices: “{type}” would fit.',

  // M8-P19
  autoFollowUp: 'When {trigger} becomes {value}, set {field} to {set}',
  autoFollowUpCheck: 'When {trigger} is {value}, set {field} to {set}',
  autoDefault: 'Give new records {set} in {field}',
  autoReminder: 'Remind about records past {date} that are not finished',
  autoForm: 'Notify the people who follow up on form submissions',
  autoSetToday: "today's date",
  autoSetNow: 'the current time',
  autoSetActor: 'the person who made the change',
  autoSetCreator: 'the person who created the record',
  autoSetChecked: 'checked',
  autoSetUnchecked: 'unchecked',
  autoSetMember: 'a particular member',
  autoCases: '{cases} of {total} times in the last {days} days.',
  autoCasesDefault: '{cases} of {total} new records in the last {days} days.',
  autoCasesReminder:
    '{cases} of {total} records whose date passed in the last {days} days were not finished by then.',
  autoCasesForm:
    '{cases} of {total} submissions in the last {days} days were edited within an hour by the same {people} people.',
  autoPreview: 'Preview',
  autoPreviewCount: 'It would have run {count} times in the last 30 days.',
  autoPreviewRecipients: 'Names: {names}',
  autoPreviewNoLabel: 'Record without a name',
  autoCreate: 'Create automation (off)',
  autoApplyDefault: 'Set default value',
  autoApplied: 'The default value is set.',
  autoUndo: 'Undo',
  autoDismiss: 'Dismiss',
  autoDueNote:
    'Runs once for each record past its date that meets the conditions, at most 500 each time.',

  // M8-P20
  saidHidden: 'Hidden: {about}.',
  saidShown: 'Shown again: {about}.',
  saidApplied: 'Applied: {about}.',
  tabHealth: 'Health',
  tabSuggestions: 'Suggestions ({count})',
  intro: 'Changes DeskDB proposes from your data. Nothing changes until you apply one.',
  none: 'No open suggestions. DeskDB looks for new ones every night.',
  showHidden: 'Show hidden suggestions',
  notNow: 'Not now',
  never: 'Never for this field',
  neverAtAll: 'Never',
  restore: 'Show again',
  hiddenUntil: 'Hidden until {date}.',
  hiddenForGood: 'Hidden.',
  apply: 'Apply',
  preview: 'Preview',
  openTable: 'Open table',
  typeDialogTitle: 'Change the type of “{field}”',
  previewHierarchy: 'Apply switches the hierarchy option of the link on. No record changes.',
  previewPersonal:
    'Apply marks the field as personal data. Members without the permission to see personal data no longer get it.',
  previewEmbedding:
    'Switch it on in the settings of the field. It sends the text to the AI provider, which costs money.',
  previewTimeSeries: 'Convert it from the menu of the table. The dialog first shows what changes.',
  badge: '{count} open suggestions',
  badgeOne: '1 open suggestion',
  allSuggestions: 'All suggestions',
  pageTaskTracker: 'A task tracker page fits these tables',
  pageCrm: 'A small CRM page fits these tables',
  pageInventory: 'An inventory page fits these tables',
  pageTimeSeries: 'A monitor page fits these tables',
  pageTeamDirectory: 'A team directory page fits these tables',
  pageBody: 'No page shows {tables} this way yet.',
  previewPage:
    'Apply opens “New page” with this template chosen. Nothing is created before you pick it.',
}

export type SuggestionMessages = typeof en
