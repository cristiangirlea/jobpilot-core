import type {Me} from "@/lib/types";

// On a server with roles the AI provider is the admins'; a member's drafts
// always come from the templates, so say so and name the way to an AI of
// their own: an assistant connected through the MCP server.
export function memberDraftsText(me:Me|null|undefined):string{
  if(!me||!me.roles||me.admin)return "";
  const own=me.agent_tokens==="off"
    ?"connect your own assistant to JobPilot's MCP server. Agent tokens are off for your account, so ask this server's admin to allow them."
    :"connect your own assistant to JobPilot's MCP server with an agent token from Settings.";
  return `Drafts here are written from your profile with fixed templates: this server's AI is kept for its admin. To have an AI assistant draft from your facts, ${own}`;
}

export function MemberDraftsNote({me}:{me:Me|null|undefined}){
  const text=memberDraftsText(me);
  return text?<p className="mb-4 rounded-xl bg-black/[0.03] px-4 py-3 text-sm">{text}</p>:null;
}
