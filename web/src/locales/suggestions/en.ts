// The texts of suggestions (relationships, field types, automations). A
// catalogue of its own that is loaded on demand, because the main catalogues are
// part of the first load (docs/TRANSLATING.md). The German one (de.ts) is typed
// by this one, so a missing key fails the type check.
export const en = {
  // M8-P17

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
