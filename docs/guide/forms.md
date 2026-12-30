# Forms

A form view lets people add records to a table by filling in a page, without seeing the table. Use it for requests, sign-ups, bug reports, or any input from people who should not edit your data directly.

## Make a form

1. In the view switcher choose **Create view** and the type **Form**.
2. Choose **Configure form**. For each field of the table you can set:
   - **Shown on the form**: only the fields you tick are asked.
   - **Field label** and **Help text**: they replace the field's name and description on the form only.
   - **Required**: the person must fill it in.
   - The order. Drag a field by its handle, or use **Move up** and **Move down**. They work with the keyboard too.
3. Under **Form settings** choose the **Theme** (**Match the app**, **Light** or **Dark**), an **Accent colour** and an optional **Cover image address**.

### How some fields look on the form

- A **Rating** field is a row of icon buttons (stars, hearts and so on, as set on the field), up to its maximum. Choose a button to set the rating. Choose the same one again, or **Clear rating**, to remove it. Each button is named like "3 of 5" and works with the keyboard and screen readers.
- A **Single select** field starts on **Choose an option**. Pick a value from the list, or go back to **Choose an option** to leave it empty. A required question cannot be sent while it is empty.

When a form cannot be sent, each wrong field gets a red border and a line that says what is missing, and the first one gets the cursor. Numbers are written in your [language](tables-and-fields.md#typing-and-pasting-numbers).

The public form uses the same fields.

### Show a question only when it applies

Choose **Show only under a condition** on a field and say when it should appear, for example "Type is Bug". The conditions are **is**, **is not**, **is empty**, **is not empty**, and for checkboxes **ticked** and **not ticked**. A hidden question is not asked, not required and not saved. The server enforces this too, so nobody can sneak a value into a hidden field. Details are in [Forms](../FORMS.md).

## Use the form inside the app

Anyone who can add records can open the form view and choose **Submit record**. Files can be attached. After sending, **Submit another** clears the form. If an upload failed, choose **Retry file uploads**. Records made this way show **via a form** in their [history](history-and-trash.md).

## Share the form outside the app

Owners and admins can publish a form so people without an account can fill it in.

1. Open the menu of the form view and choose **Publish public link**.
2. Confirm the first question. A new link **replaces** any link made before.
3. Choose whether respondents must sign in. Confirm to require sign-in, or cancel to allow anonymous answers.
4. Enter a **maximum number of responses**, or leave it empty for no limit.

The link is copied to your clipboard. Send it to people. When the limit is reached, the form stops taking answers.

To close the form, choose **Revoke public link** in the same menu. Publishing again also closes the old link.

Things to know about a public form:

- File uploads are only possible in the form inside the app, not in a public one.
- External cover images do not load on public pages.
- Anonymous answers cannot be traced to a person. Do not collect more than you need.
- Answers arrive as ordinary records. You can react to them with an [automation](automations.md) ("A form is submitted"), for example to send a mail.
