import { useCallback, useEffect, useRef, useState } from "react";

interface PollState<T> {
  data: T | undefined;
  error: string | undefined;
  loading: boolean;
  refresh: () => void;
}

// usePoll fetches on mount and on an interval, with a manual refresh. The MVP uses
// polling for real-time feel (frontend-plan.md §"Real-Time Updates" Option B).
export function usePoll<T>(
  fetcher: () => Promise<T>,
  intervalMs = 5000,
  deps: unknown[] = []
): PollState<T> {
  const [data, setData] = useState<T>();
  const [error, setError] = useState<string>();
  const [loading, setLoading] = useState(true);
  const savedFetcher = useRef(fetcher);
  savedFetcher.current = fetcher;

  const load = useCallback(async () => {
    try {
      const d = await savedFetcher.current();
      setData(d);
      setError(undefined);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    load();
    const t = setInterval(load, intervalMs);
    return () => clearInterval(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [intervalMs, ...deps]);

  return { data, error, loading, refresh: load };
}
