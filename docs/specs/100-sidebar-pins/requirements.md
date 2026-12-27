# Spec 100: sidebar pins and uploaded icons

Owner request, 2026-12-27: pin projects, Workbench spaces and agents to the
sidebar, and use an own picture as the icon of a project, a space or an agent.

## Requirements

- **REQ-PIN-001** The sidebar shows up to three sections under the main pages:
  Projects, Spaces and Agents. A section with nothing pinned is not shown.
- **REQ-PIN-002** The owner folds and unfolds each section. The browser
  remembers it. A folded section still marks that a pinned item needs the owner.
  The icon-only rail always shows the icons of the pins.
- **REQ-PIN-003** Pins are kept on the server, so every browser shows the same:
  `pinned` of a project, `pinned` of a space in the Workbench layout, and
  `pinned_at` of a room (`POST /v1/rooms/{name}/pin` with `{"pinned": bool}`).
  Only the projects, spaces and agents of this laptop can be pinned.
- **REQ-PIN-004** `POST /v1/icons` takes one multipart `file` (PNG or JPEG, at
  most 512 KB and 1024 pixels a side) and answers `{"icon": "img:<id>"}`.
  `GET /v1/icons/{id}` serves it. The browser scales any picture it can open,
  SVG too, down to a 160 pixel PNG before it sends it. The id is a hash of the
  content.
- **REQ-PIN-005** The icon of a project and of a space is a built-in icon name
  or `img:<id>`. A space without an icon shows the first letter of its name. An
  agent avatar can be `{"kind": "image", "image": "img:<id>"}`; it keeps the
  sprite it had for places that only draw sprites.
- **REQ-PIN-006** A row shows a dot when it needs the owner (amber), works
  (green) or finished unseen (blue), and opens the project, the space
  (`#/workbench?space=<id>`) or the chat.
- **REQ-PIN-007** The owner pins from the menu of the project, the space or the
  agent, or with "+" on a section that is already there, and unpins there or on
  the row.

## Not covered

- Uploaded pictures that nothing uses any more are not deleted.
- Pins cannot be reordered.
