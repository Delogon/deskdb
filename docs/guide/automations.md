# Automations

An automation does work for you. When something happens (a trigger), and the conditions you set are true, it runs steps one after the other. For example: when a task is set to Done, create a log record and mail the project lead.

Owners, admins and editors can build automations. They belong to a base. You find them on the **Base overview**, under **Automations**.

## Build one

1. Choose **Automations**, then **New automation**, and give it a **Name**.
2. Under **Trigger** choose **When**:

   | Trigger | Starts when |
   |---|---|
   | **A record is created** | A record is added, also by import, form or API. |
   | **A record is updated** | Values of a record change. Optionally, **Only when one of these fields changes**. |
   | **A record is deleted** | A record goes to the trash. |
   | **A form is submitted** | A shared form gets an answer. |
   | **On a schedule** | Every few minutes (**Every few minutes**), or by a **Cron expression** with a **Time zone**. |
   | **A webhook is received** | Another program calls the automation's secret address. |

3. Optionally add **Conditions**. They work like [view filters](views.md#filter-sort-group-and-hide). If the record does not match, the run ends as skipped.
4. Add **Steps** with **Add step**. Move them up or down. Each step is one of:

   | Step | Does |
   |---|---|
   | **Create a record** | Adds a record to a table of the base. |
   | **Update a record** | Sets fields of a record. |
   | **Delete a record** | Moves a record to the trash. |
   | **Send an email** | Sends a text mail to members or addresses. |
   | **Notify members in the app** | Puts a message in their inbox. |
   | **Call a URL** | Sends a web request, for example to another service. You can add headers. A header marked **Secret** is stored encrypted. |

5. Fill each value. You can write **Text with references**, choose a **Reference** (for example the record that fired the trigger, or the result of an earlier step), or type a **Fixed value**. **Insert reference…** shows what is available.
6. Choose **Create automation** and switch it on (**On**). A new automation starts switched off.

## Suggestions from what you do

Once a day DeskDB counts what people keep doing by hand, such as setting a
date whenever a task is done. Table health then suggests an automation or a
default value, with the numbers behind it and a preview. An automation you
accept is created turned off, for you to check and turn on. Details:
[Suggested automations](../AUTOMATIONS.md#suggested-automations).

## Test and watch

- **Test** runs the automation once now with a **Sample record**, to see what it would do. A test makes real changes, so use a test base if the steps write data.
- **Run history** lists every run with its result and, for each step, what went in and what came out and any error. Use it when something does not work as you expected.
- If an automation fails, its owner gets a notification (**An automation failed**) that links to it.

## Things to know

- An automation runs with the rights of its owner.
- An automation that changes records can set off another one. By default an automation does not fire itself again. The switch **May fire itself again** changes that, so be careful. Chains of runs are limited by your administrator ([configuration reference](../admin/configuration.md#automations)).
- A schedule that is missed while the server was off runs once when the server is back.
- E-mail steps need e-mail set up on the server. Mail to addresses outside the workspace is limited per hour.
- Calls to URLs on private networks are refused unless your administrator allowed them. See [Outbound requests](../SECURITY.md#outbound-requests).
- **Webhook trigger**: after you save, the secret address and signing secret appear once. **New URL and secret** replaces them. You can tick **Require a signature** to make the sender prove who it is.
- A mail step can send data to people outside your workspace. Only put in it what they may read.

Reference with all settings and limits: [Automations](../AUTOMATIONS.md). To tell another system about changes without building steps, use [webhooks](../WEBHOOKS.md).
