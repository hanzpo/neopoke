// What content.js expects of a browser extension, so it runs in a plain page: its
// message listener is kept for ariel.js to call, and auto-fill buttons stay off.
(() => {
  globalThis.__arielHandlers = [];
  globalThis.browser = {
    runtime: {
      id: "ariel",
      onMessage: { addListener: (fn) => globalThis.__arielHandlers.push(fn) },
      sendMessage: async () => undefined,
    },
    storage: { local: { get: async () => ({ settings: { showButton: false } }) } },
  };
})();
