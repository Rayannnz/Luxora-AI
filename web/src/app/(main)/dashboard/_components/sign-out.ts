/** Leaves by a form of its own: the menu that calls this closes, and would take a form inside it along. */
export function signOut() {
  const form = document.createElement("form");
  form.method = "post";
  form.action = "/auth/sign-out";
  document.body.append(form);
  form.submit();
}
