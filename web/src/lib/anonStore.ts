// anonStore — short links a guest creates are kept here (in the browser) so they survive a
// refresh. When the user signs up we can "claim" them. Click data is deliberately not here;
// it's the hook to register.

const KEY = "lnkby.anonLinks";

export interface AnonLink {
  key: string;
  target: string;
  createdAt: number;
}

export const anonStore = {
  list(): AnonLink[] {
    try {
      const raw = localStorage.getItem(KEY);
      return raw ? (JSON.parse(raw) as AnonLink[]) : [];
    } catch {
      return [];
    }
  },

  add(link: AnonLink) {
    const all = anonStore.list();
    all.unshift(link);
    localStorage.setItem(KEY, JSON.stringify(all.slice(0, 50)));
  },

  remove(key: string) {
    localStorage.setItem(KEY, JSON.stringify(anonStore.list().filter((l) => l.key !== key)));
  },

  clear() {
    localStorage.removeItem(KEY);
  },
};
