package cli

func init() {
	helpTexts["pages"] = `deskdb pages list <base> [--json]
deskdb pages pull <base> [page...] [-o dir] [--json]
deskdb pages diff <base> <file|dir>... [--json]
deskdb pages push <base> <file|dir>... [--dry-run] [--force] [--json]

list shows the pages of a base that you see. pull writes each of them, or the
ones named by name or id, to a JSON file in the directory dir (default:
pages). A directory given to diff or push stands for its *.page.json files.

diff compares files with the base as it is now, block by block:
  + exists in the base only        - exists in the file only
  ~ differs: from the file -> to the base
Blocks are matched by their id. With a directory it also lists the pages that
have no file. When nothing differs the output is "No differences."

push writes the name, icon and document of each file as a new version of its
page. It first checks every file with a dry run; when one is refused, nothing
is written. A page that changed on the server since the pull is refused
unless --force is given; --force overwrites every such page among the files
named, so name only those you mean. push does not create or delete pages and
does not change who sees them. After a push the file holds the new version.
--dry-run shows what would change and writes nothing, also not the file.
`
	summaries["pages"] = "List, pull, diff and push the pages of a base as JSON files"
	commandOrder = append(commandOrder, "pages")
	Commands = append(Commands, "pages")
}
