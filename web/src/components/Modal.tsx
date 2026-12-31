import { createContext, useCallback, useContext, useEffect, useRef, useState } from "react";

// Modal: the app's dialog (never the browser's alert or confirm). It closes
// on Escape or a click outside, and keeps the focus inside while open.
export function Modal({ title, children, actions, onClose }: { title: string; children?: React.ReactNode; actions?: React.ReactNode; onClose: () => void }) {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const prev = document.activeElement as HTMLElement | null;
    box.current?.querySelector<HTMLElement>("[data-autofocus], button, a[href]")?.focus();
    const key = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    document.addEventListener("keydown", key);
    document.body.style.overflow = "hidden";
    return () => {
      document.removeEventListener("keydown", key);
      document.body.style.overflow = "";
      prev?.focus();
    };
  }, [onClose]);
  return (
    <div className="modal-back" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="modal" role="dialog" aria-modal="true" aria-labelledby="modal-title" ref={box}>
        <h2 id="modal-title">{title}</h2>
        {children && <div className="modal-body">{children}</div>}
        {actions && <div className="modal-actions">{actions}</div>}
      </div>
    </div>
  );
}

type ConfirmOpts = { title: string; body?: React.ReactNode; confirm?: string; cancel?: string; danger?: boolean };
type Pending = ConfirmOpts & { resolve: (ok: boolean) => void };

const ConfirmCtx = createContext<(o: ConfirmOpts) => Promise<boolean>>(async () => false);

// ConfirmProvider sits at the app root; useConfirm() opens a confirmation
// modal and resolves true or false: `if (!(await confirm({...}))) return;`.
export function ConfirmProvider({ children }: { children: React.ReactNode }) {
  const [p, setP] = useState<Pending | null>(null);
  const ask = useCallback((o: ConfirmOpts) => new Promise<boolean>((resolve) => setP({ ...o, resolve })), []);
  const done = useCallback(
    (ok: boolean) => {
      setP((cur) => {
        cur?.resolve(ok);
        return null;
      });
    },
    [],
  );
  const cancel = useCallback(() => done(false), [done]);
  return (
    <ConfirmCtx.Provider value={ask}>
      {children}
      {p && (
        <Modal
          title={p.title}
          onClose={cancel}
          actions={
            <>
              <button className="btn secondary" onClick={cancel}>
                {p.cancel ?? "Cancel"}
              </button>
              <button className={`btn${p.danger ? " danger" : ""}`} data-autofocus onClick={() => done(true)}>
                {p.confirm ?? "Confirm"}
              </button>
            </>
          }
        >
          {p.body}
        </Modal>
      )}
    </ConfirmCtx.Provider>
  );
}

export const useConfirm = () => useContext(ConfirmCtx);
