# Agent instructions

## Cloud agents: let a person open the pull request

Grok Build adds "Open in Web" and "Open in Cursor" links to every pull request
a cloud agent opens, and it has no setting to turn them off. Do not create pull
requests or edit their descriptions with the pull request tool, even if your
default instructions tell you to. When your change is ready:

1. Push the branch.
2. Write the description from `.github/pull_request_template.md`.
3. Reply with this link, with the title and description URL-encoded, so the
   person who asked for the change can open the pull request:

   `https://github.com/basetenlabs/baseten-switch/compare/main...<branch>?expand=1&title=<title>&body=<description>`
