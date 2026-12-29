import type { RoomRow } from "../api/rooms";

/* Spec 94: the project chat of the session an agent is in, or null when its
   presence is not in a project. The link opens the root chat of the project
   (presence.project_agent / presence.project_session_id, falling back to the
   row name and session id): a local row opens the project chat view; a remote
   row keeps its chat route with the project as a query target. */
export function projectChatLink(row: RoomRow): string | null {
  const presence = row.presence;
  const project = presence ? presence.project || "" : "";
  if (!project) {
    return null;
  }
  const agent = (presence && presence.project_agent) || row.name;
  const session = (presence && presence.project_session_id) || (presence ? presence.session_id : "") || "";
  if (row.device) {
    return (
      "#/chats/" +
      encodeURIComponent(row.device + "~" + agent) +
      "?project=" +
      encodeURIComponent(project) +
      "&session=" +
      encodeURIComponent(session)
    );
  }
  return (
    "#/projects/" +
    encodeURIComponent(project) +
    "/chats/" +
    encodeURIComponent(agent) +
    "?session=" +
    encodeURIComponent(session)
  );
}
