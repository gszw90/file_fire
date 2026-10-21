import {
  createContext,
  useContext,
  useState,
  useRef,
  useEffect,
  type ReactNode,
} from "react";
const Context = createContext<(text: string) => void>(() => {});
export function ToastProvider({ children }: { children: ReactNode }) {
  const [text, setText] = useState("");
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  return (
    <Context.Provider
      value={(value) => {
        clearTimeout(timer.current);
        setText(value);
        timer.current = setTimeout(() => setText(""), 3000);
      }}
    >
      {children}
      <div className="toast" role="status" aria-live="polite">
        {text}
      </div>
    </Context.Provider>
  );
}
export const useToast = () => ({ show: useContext(Context) });
