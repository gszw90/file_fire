import Icon from "./Icon";
import { useId, useRef, useState } from "react";
import type { Attachment } from "../types";

export default function ImagePreview({ attachment }: { attachment: Attachment }) {
 const dialog = useRef<HTMLDialogElement>(null);
 const title = useId();
 const [open, setOpen] = useState(false);
 return <>
  <button className="image-open" aria-label={`放大查看图片：${attachment.name}`} onClick={() => { setOpen(true); dialog.current?.showModal(); }}>
   <img src={attachment.preview_path} loading="lazy" alt={attachment.name} />
  </button>
  <dialog className="image-preview" ref={dialog} aria-labelledby={title} onClose={() => setOpen(false)} onClick={event => {
   if (event.target === event.currentTarget) dialog.current?.close();
  }}>
   <div className="panel-title">
    <h2 id={title}>{attachment.name}</h2>
    <button className="icon-button" aria-label="关闭大图" onClick={() => dialog.current?.close()}><Icon name="close" /></button>
   </div>
   {open && <img className="preview-image" src={attachment.preview_path} alt={`大图：${attachment.name}`} />}
  </dialog>
 </>;
}
