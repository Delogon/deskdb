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
  fieldTypeBody:
    'All {filled} filled values of {records} records fit the type “{type}”. Open the field’s menu to preview the change.',
  fieldTypeBodyValues:
    'The {filled} filled values of {records} records repeat {count} choices: “{type}” would fit. Open the field’s menu to preview the change.',

  // M8-P19
}

export type SuggestionMessages = typeof en
