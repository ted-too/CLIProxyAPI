import { X } from "lucide-react";
import { useEffect, useId, useRef, type ReactNode } from "react";

type ModalProps = {
  open: boolean;
  onClose: () => void;
  title: string;
  /** One line under the title saying what this is for. */
  description?: string;
  children: ReactNode;
};

/**
 * A dialog over the page for a short task. It is the browser's own modal
 * dialog, so focus stays inside it, Escape closes it, and focus returns to
 * whatever opened it.
 */
export function Modal({ open, onClose, title, description, children }: ModalProps) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleId = useId();

  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    if (open && !element.open) element.showModal();
    if (!open && element.open) element.close();
  }, [open]);

  return (
    <dialog
      ref={dialog}
      aria-labelledby={titleId}
      onClose={onClose}
      // A click on the backdrop lands on the dialog element itself.
      onClick={(event) => event.target === dialog.current && onClose()}
      className="mx-auto mb-auto mt-[14vh] w-[min(92vw,460px)] rounded-2xl border border-line bg-panel p-0 text-ink shadow-2xl backdrop:bg-black/55 backdrop:backdrop-blur-[2px]"
    >
      <div className="p-6">
        <div className="flex items-start justify-between gap-4">
          <div className="min-w-0">
            <h2 id={titleId} className="text-base font-semibold text-ink">
              {title}
            </h2>
            {description && (
              <p className="mt-1 text-[13px] leading-5 text-ink-muted">{description}</p>
            )}
          </div>
          <button
            type="button"
            className="icon-btn press -mr-2 -mt-1 shrink-0"
            aria-label="Close"
            onClick={onClose}
          >
            <X aria-hidden size={16} />
          </button>
        </div>
        <div className="mt-5">{children}</div>
      </div>
    </dialog>
  );
}
