import Icon from "./Icon";
import { useEffect, useId, useRef, useState } from "react";
import qrcode from "qrcode-generator";
import { asError, createInvite } from "../api";
export default function InviteDialog({
  roomId,
  onClose,
}: {
  roomId: string;
  onClose: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [url, setUrl] = useState("");
  const [error, setError] = useState("");
  const [copyStatus, setCopyStatus] = useState("");
  const [tab, setTab] = useState(0);
  const input = useRef<HTMLInputElement>(null);
  const request = useRef<Promise<{ url: string }> | null>(null);
  const title = useId();
  useEffect(() => {
    dialog.current?.showModal();
    let alive = true;
    request.current ??= createInvite(roomId);
    void request.current.then(
      (result) => {
        if (alive) setUrl(result.url);
      },
      (e) => {
        if (alive) setError(asError(e).message);
      },
    );
    return () => {
      alive = false;
    };
  }, [roomId]);
  let qr = "";
  if (url) {
    const code = qrcode(0, "M");
    code.addData(url);
    code.make();
    qr =
      "data:image/svg+xml," +
      encodeURIComponent(code.createSvgTag({ scalable: true, margin: 4 }));
  }
  async function copy() {
    if (navigator.clipboard?.writeText) {
      try {
        await navigator.clipboard.writeText(url);
        setCopyStatus("邀请链接已复制");
        return;
      } catch {
        // Try copying the selected link if clipboard access is denied.
      }
    }
    input.current?.focus();
    input.current?.select();
    let copied = false;
    try {
      copied = document.execCommand("copy");
    } catch {
      // Keep the link selected for manual copy.
    }
    setCopyStatus(copied ? "邀请链接已复制" : "复制失败，请手动复制");
  }
  return (
    <dialog ref={dialog} aria-labelledby={title} onCancel={onClose}>
      <div className="panel-title">
        <h2 id={title}>邀请加入会话</h2>
        <button className="icon-button" aria-label="关闭邀请" onClick={onClose}>
<Icon name="close" />
</button>
      </div>
      <div role="tablist" aria-label="邀请方式">
        {["邀请链接", "邀请二维码"].map((name, index) => (
          <button
            id={`${title}-${index}`}
            aria-controls={`${title}-panel`}
            key={name}
            role="tab"
            tabIndex={tab === index ? 0 : -1}
            aria-selected={tab === index}
            onClick={() => setTab(index)}
            onKeyDown={(e) => {
              if (["ArrowLeft", "ArrowRight", "Home", "End"].includes(e.key)) {
                e.preventDefault();
                const next =
                  e.key === "Home" ? 0 : e.key === "End" ? 1 : 1 - tab;
                setTab(next);
                document.getElementById(`${title}-${next}`)?.focus();
              }
            }}
          >
            {name}
          </button>
        ))}
      </div>
      <div
        role="tabpanel"
        id={`${title}-panel`}
        aria-labelledby={`${title}-${tab}`}
      >
        {error ? (
          <p role="alert">{error}</p>
        ) : !url ? (
          <p role="status">正在生成邀请…</p>
        ) : tab === 0 ? (
          <>
            <label htmlFor={`${title}-url`}>邀请链接</label>
            <input
              ref={input}
              id={`${title}-url`}
              readOnly
              value={url}
              onFocus={(e) => e.target.select()}
            />
            <button className="primary full" onClick={() => void copy()}>
              复制链接
            </button>
            <p role="status">{copyStatus}</p>
          </>
        ) : (
          <div className="qr">
            <img src={qr} alt="邀请二维码" width={220} height={220} />
            <p>用手机扫码加入</p>
            <small>{url}</small>
          </div>
        )}
      </div>
      <p className="notice">
        持有此链接或二维码的人可以查看本会话全部历史消息和附件
      </p>
      <p className="fine">
        每张邀请限一名新成员成功加入。需要再次邀请时，请重新打开此窗口。
      </p>
    </dialog>
  );
}
