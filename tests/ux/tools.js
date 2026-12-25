// The stand-in executor does what it is told between the brackets. The words in
// front are the owner's, and nothing in Alex acts on them by itself.
const uses = (tool, text, args) => `${text} [FAKE:TOOL:${tool}:${JSON.stringify(args)}]`;

// asks has the model carry out a request of the owner.
export const asks = (text, action, args = {}) => uses("alex_owner_request", text, { action, ...args });

// looks has the model read how the work stands and say it.
export const looks = (text, args = {}) => uses("alex_mission_status", text, args);

// notes has the model write something down.
export const notes = (text, args) => uses("alex_kb_write", text, args);
