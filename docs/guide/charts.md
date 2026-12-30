# Charts

A chart view draws the numbers of a table: records per month, tickets per status, the readings of one device by the hour. It is a view like the others, so it follows the view's filter, and the people who may see the table may see the chart.

## Make a chart

1. In the view switcher choose **Create view** and the type **Chart**.
2. Under **Chart settings** choose:
   - **Chart type**: **Line**, **Area**, **Bar** or **Stacked bar**.
   - **Horizontal axis (x)**: a date or date and time field, or a single select field.
   - **Group dates by**: **Automatic**, or a span from **Minute** to **Year**. Automatic picks the finest span that keeps the chart under 500 points for the time range you look at. Weeks start on Monday.
   - **Time zone**: the zone in which the spans start, for example `Europe/Berlin`. A day that has 23 or 25 hours because the clocks change is still one point. Empty uses the time zone of your browser.
   - **Numbers (vertical axis)**: one to three of **Count of records**, **Sum**, **Average**, **Minimum** or **Maximum** of a number field.
   - **Split into series by**: a single select, collaborator or text field. The twelve values with the most records get a series each; everything else is summed as **Other**.
   - **Time range** for a date axis: **Last day**, **Last week**, **Last month**, **Last year**, **All** or **Custom**.
3. The chart appears below the settings as soon as they are complete and follows every change you make, before anything is saved. A new chart starts as a **Bar** chart when the horizontal axis is a single select field and as a **Line** chart for a date axis; a type you choose yourself stays. Choose **Apply** to save the settings. **Chart settings** opens the form again.

Everybody who looks at a chart can change the time range with the buttons above it; this changes only what you see, not the saved setting.

## Two examples

**Readings per hour for one device.** Table *Readings* with a field *Taken* (date and time), a field *Device* and a number field *Value*. In the view, filter **Device is "pump-3"**. In the chart: type **Line**, x axis *Taken*, **Group dates by** **Hour**, numbers **Average** of *Value* and **Maximum** of *Value*, time range **Last week**. Hours without a reading stay on the axis, with a count of 0 and no average, so the line does not skip them.

**Orders per month by status.** Table *Orders* with a field *Ordered* (date), a single select *Status* and a number field *Amount*. In the chart: type **Stacked bar**, x axis *Ordered*, **Group dates by** **Month**, numbers **Count of records**, **Split into series by** *Status*, time range **Last year**. For the amount instead of the count choose **Sum** of *Amount*.

A chart does not need a date: with a single select field on the x axis, **Count of records** gives tickets per status.

## Reading a chart without the mouse or without seeing it

- Press **Tab** to focus the chart. The arrow keys **Left** and **Right** move between points, **Up** and **Down** between series, **Home** and **End** jump to the first and last point, **Escape** leaves. Each point is read out as series, point and value.
- A short text above the chart says what is shown, how many points there are, the first and the last point, and the highest and the lowest value. Screen readers get it as the chart's name.
- **Show as table** swaps the drawing for a table with the same numbers. The chart is not needed to read anything.
- Series differ by colour and also by marker and dash (lines) or by pattern (bars and areas), so they can be told apart without colour.
- **Download CSV** saves the numbers of the chart.

## Hidden fields and personal data

A chart over a field you cannot see shows a notice instead of numbers, the same as a grid shows no column for it. A sum, average, minimum or maximum over a field with personal data is never drawn for someone without the permission to see personal data. See [Personal data](personal-data.md).

## Charts on a page

A [page](../PAGES.md#charts-and-numbers) has a `chart` block with the same numbers, plus a pie
chart, and a `metric` block for a single number.

## Share a chart

A chart view can be published like other views (**Publish public link**). The page of the link has no scripts, so it shows the numbers of the chart as a table, for what the Viewer role sees. The view's filter applies; the time range is the saved one, and the time zone is UTC unless the chart names one.

## Limits

- At most 2,000 points. If a span would give more, DeskDB says which coarser span to use, or you narrow the time range.
- With a split into series, empty spans between records are not filled.
- Without the setting **Time zone** a shared chart uses UTC.

For programs: the same numbers come from `POST /tables/{id}/records/aggregate` (group by a field with `bucket`, `timeZone` and `fill`) and from the `deskdb_aggregate` tool (`bucket`, `time_zone`, `fill`). See the [API overview](../API.md).
