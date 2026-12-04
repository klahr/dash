// The wall views (/wall?view=<id>): the built-in ones, and any added to this
// folder. A view is a module in web/static/wallviews/ named <id>.js that
// default-exports { id, name, mount, update, … } (docs/wall.md, "Write your
// own wall view"); listing it here is what lets the wall load it. The wall
// loads only the modules listed here, from this folder: never a URL from
// the link.
//
// The wall's host (wall.js) and Organization → Wall view (app/wallview.js)
// both read this list. Keep it free of anything but the list: a TV with a
// wall token loads it with no session.

// VIEWS are the views by id, in the order Organization → Wall view offers
// them. An id is the module's file name, without .js.
export const VIEWS = [
  { id: "dashboard", name: "Dashboard" },
  { id: "dive", name: "Dive" },
];

// DEFAULT_VIEW is the view of a link without ?view=, or with an unknown one.
export const DEFAULT_VIEW = "dashboard";

// viewID is the view a link asks for, if there is one by that id, else the
// default.
export function viewID(id) {
  return VIEWS.some((v) => v.id === id) ? id : DEFAULT_VIEW;
}
