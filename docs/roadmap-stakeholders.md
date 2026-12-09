# GrepDocs Roadmap — What to Expect

GrepDocs gives you one place to browse, search, and edit documentation that's scattered across
many git repositories, and push edits straight back to source control. This page tracks what's
coming, grouped into **Now / Next / Later** — no fixed dates, just the order things arrive in.

A note on availability: the first version of the web interface is in **Now**, and the first
release you can install on your own server is in **Next**. That release focuses on reading
documentation; editing, search, AI assistant access, and groups arrive afterwards, each with its
own screens. GrepDocs is open source (MIT). A hosted version, for teams who would rather not run
it themselves, comes later.

## Now

- **Connect more than one account per provider.** You can link several GitHub accounts — for
  example a personal and a work account — and choose which one a repository comes from.
- **Safer, finer-grained GitHub access.** GrepDocs now connects to GitHub as an installable app:
  you choose exactly which repositories it can see (or all of them, in one click), it only asks
  for the access it needs to read and update documentation, and its access renews automatically
  instead of relying on a permanent key. Unlinking an account also cuts off GrepDocs' access to it
  on GitHub's side.
- **Choose which repositories to track.** You can pick the repositories GrepDocs should keep an
  eye on, and the branch to follow in each.
- **Bring in the latest documentation on demand.** Ask GrepDocs to update a tracked repository and
  it pulls in the current Markdown documentation from the branch you follow, in the background,
  and tells you whether it worked and when it happened — and if not, what to do about it (for
  example, reconnect your account).
- **A first web app for reading documentation.** Sign in, connect GitHub, pick repositories, and
  browse and read their documentation in one place: connecting accounts, picking repositories, a
  page that shows whether each one is up to date, updates it on request or each time you open
  GrepDocs, and lets you change its branch or stop following it, each repository's documents as a
  folder tree, and each document formatted as on GitHub or as plain source, with links between
  documents that keep you in GrepDocs. The app also has a consistent look, in light and dark, with a
  proper sign-in page and clear empty and loading states on every page.

## Next

- **Run GrepDocs on your own server.** The first release: a single package you install with its
  database next to it, configure for your own Google sign-in and GitHub connection, and upgrade
  from one version to the next without losing data. You choose who can sign in (for example only
  people with an email address at your company). It comes with a step-by-step setup guide, and
  with what makes it safe to open up to others: protection against misuse (such as too many
  requests at once), and a clear message when signing in with Google fails.
- **See what your GrepDocs server is doing.** For whoever runs GrepDocs: activity logs,
  performance figures and step-by-step timings of each request and each update, ready to send to
  standard monitoring tools (such as Grafana). It is off until you turn it on.

## Later

- **Run several copies of GrepDocs side by side.** For larger setups, such as Kubernetes: install
  updates without downtime, and keep working if one server goes down.

- **Choose which files count as documentation.** Include or exclude specific files and folders
  instead of every Markdown file in the repository.
- **Edit documentation and publish it back.** Edit with a live preview, review your changes, and
  commit them to the source repository with your own message — with a safety check if the file
  changed upstream in the meantime.
- **Search across everything you track.** One search box across all your tracked documentation,
  not per-repository.
- **Let AI assistants answer from your documentation.** Connect an AI assistant (such as Claude
  or Codex) to GrepDocs so it can find, read and cite the documentation you track, without access
  to the repositories themselves or copies of them. It can only read, and you can cut off its
  access at any time.
- **Organize repositories into groups.** Group related repositories together to keep large sets of
  documentation navigable, and limit an AI assistant to just one group.

## Not yet planned

- **Bitbucket and GitLab support.** GrepDocs is being built so additional providers can be added
  later; GitHub is the only one supported for now.
- **Automatic updates.** Updating each time you open GrepDocs comes with the first web app.
  Beyond that: keeping documentation up to date without asking, for example whenever the
  repository changes.
- **Hosted GrepDocs.** A version run for you, so you can sign in and start without installing
  anything — the same product as the one you can install yourself.
- **Signing in with your company's own login.** Besides Google, for companies that use another
  sign-in provider.
- **Changing the server's encryption key.** Replacing the key that protects stored GitHub access
  without everyone having to reconnect GitHub.
- **Signing in with more than one identity.** For example email and GitHub, merged into one
  account. Suggested by the community and under consideration.
- **Sharing an account across multiple users.** Each linked account belongs to one person, even
  when a team runs GrepDocs on one server together; team or shared accounts are a bigger question
  for later.
