// Runs the Job Form Autofill extension's content script and classifier in a page the
// daemon drives over CDP: a stand-in for the extension's messaging, then scan and fill
// entry points that do what its background worker does. Loaded after shim.js and the
// extension's own files.
(() => {
  const ask = (message) =>
    new Promise((resolve) => {
      for (const handler of globalThis.__arielHandlers) {
        if (handler(message, {}, resolve) === true) return;
      }
      resolve(null);
    });

  globalThis.__arielScan = async (data) => {
    const scan = await ask({ type: "jaf:scan" });
    const fields = (scan?.fields || []).map((f) => ({ ...f, frameId: 0, uid: `0_${f.id}` }));
    const j = scan?.job || {};
    const job = { title: j.title || document.title, company: j.company || data.company || "", location: j.location || "" };
    job.country = JAF_VALUES.countryFromText(job.location) || JAF_VALUES.countryFromText(job.title) || null;
    globalThis.__arielState = { fields, job };
    const pending = fields.filter((f) => !f.hasValue);
    const requests = pending.length && data.useJev ? JAF_CLASSIFY.buildJevRequests(pending, data, { title: document.title, url: location.href }, job) : [];
    const facts = JAF_CLASSIFY.applicantState(data, { title: document.title, url: location.href }, job, pending);
    return { count: fields.length, job, requests, facts };
  };

  globalThis.__arielFill = async (data, replies) => {
    const { fields, job } = globalThis.__arielState;
    let answers = {};
    for (const [request, response] of replies || []) {
      if (response) Object.assign(answers, JAF_CLASSIFY.parseJevResponse(request, response));
    }
    if (!Object.keys(answers).length) answers = null;
    const decisions = JAF_CLASSIFY.decide(fields, data, answers, job);
    const byUid = Object.fromEntries(fields.map((f) => [f.uid, f]));
    const items = decisions.map((d) => {
      const field = byUid[d.uid];
      const item = { id: field.id, status: d.status, reason: d.reason, key: d.key, keyLabel: d.keyLabel, confidence: d.confidence, plan: d.plan, required: field.required };
      if (d.plan?.action === "file") item.file = data.files[d.plan.fileKey];
      return item;
    });
    const res = await ask({ type: "jaf:fill", items });
    const results = Object.fromEntries((res?.results || []).map((r) => [`0_${r.id}`, r]));
    const rows = decisions.map((d) => {
      const field = byUid[d.uid];
      const r = results[d.uid];
      let status = d.status;
      if (status === "fill") status = r?.ok ? "filled" : "failed";
      return {
        label: field.label || field.placeholder || field.name || "(unlabeled field)",
        required: Boolean(field.required),
        status,
        key: d.keyLabel || "",
        value: d.plan?.action === "file" ? d.plan?.display || "" : String(d.plan?.display ?? "").slice(0, 200),
        confidence: d.confidence ?? null,
        reason: r && !r.ok ? r.error : d.reason || "",
      };
    });
    return { rows, job, classifier: answers ? "jev" : "heuristic" };
  };

  const visible = (el) => !!el && !!(el.offsetWidth || el.offsetHeight || el.getClientRects().length);
  const q = (id) => [...document.querySelectorAll(`[data-automation-id="${id}"]`)].find(visible);
  const setValue = (el, value) => {
    const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(proto, "value").set.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
    el.dispatchEvent(new Event("change", { bubbles: true }));
    el.dispatchEvent(new Event("blur", { bubbles: true }));
  };
  const press = (el) => {
    const target = el.closest('[data-automation-id="click_filter"]') ? el : el.parentElement?.querySelector('[data-automation-id="click_filter"]') || el;
    target.click();
  };
  const byText = (re) => [...document.querySelectorAll("button, a, [role=button]")].find((el) => visible(el) && re.test((el.textContent || el.getAttribute("aria-label") || "").trim()));

  // One step through Workday's front door: Apply, Apply Manually, sign in or make the
  // account. Returns what it did, or "form" once the application itself shows.
  globalThis.__arielWorkday = (account, mayCreate) => {
    const text = document.body?.innerText || "";
    if (/verify (your )?(email|account)|verification (email|link)|check your email/i.test(text) && !q("legalNameSection_firstName")) return "verify";
    const signingIn = q("signInContent");
    if (!signingIn && (q("legalNameSection_firstName") || (q("applyFlowPage") && document.querySelectorAll("input, select, textarea").length > 2))) return "form";
    const create = q("createAccountSubmitButton") || (q("verifyPassword") && q("password"));
    if (create) {
      if (!account || !mayCreate) return "need-account";
      setValue(q("email"), account.email);
      setValue(q("password"), account.password);
      setValue(q("verifyPassword"), account.password);
      const box = q("createAccountCheckbox");
      if (box && !box.checked) box.click();
      press(q("createAccountSubmitButton") || byText(/^create account$/i));
      return "created";
    }
    const withEmail = q("SignInWithEmailButton");
    if (withEmail) {
      withEmail.click();
      return "sign-in-with-email";
    }
    const signIn = q("signInSubmitButton");
    if (signIn && q("password")) {
      if (account) {
        setValue(q("email"), account.email);
        setValue(q("password"), account.password);
        press(signIn);
        return "signed-in";
      }
      const link = q("createAccountLink") || byText(/^create account$/i);
      if (link) {
        link.click();
        return "to-create";
      }
      return "need-account";
    }
    const manual = q("applyManually") || byText(/^apply manually$/i);
    if (manual) {
      manual.click();
      return "apply-manually";
    }
    const apply = q("adventureButton") || byText(/^apply$/i);
    if (apply) {
      apply.click();
      return "apply";
    }
    return "waiting";
  };

  // A job page whose form sits behind an Apply button: press it once.
  globalThis.__arielMark = (mark) => {
    if (mark) {
      globalThis.__arielTitle ??= document.title;
      document.title = `${mark} ${globalThis.__arielTitle}`;
    } else if (globalThis.__arielTitle !== undefined) {
      document.title = globalThis.__arielTitle;
      delete globalThis.__arielTitle;
    }
  };

  globalThis.__arielOpenForm = () => {
    const el = byText(/^(apply|apply now|apply for this (job|position|role)|i'?m interested)$/i);
    if (!el) return false;
    el.click();
    return true;
  };
})();
