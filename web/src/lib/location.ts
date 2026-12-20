// Full page loads, in one place so tests can replace them: the browser
// doesn't let them be stubbed on `location` itself.
export const page = {
  assign: (url: string) => location.assign(url),
  reload: () => location.reload(),
};
