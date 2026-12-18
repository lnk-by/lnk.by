# Translation review (Russian, Hebrew)

Draft translations of the web app UI, made with a shared glossary (below) for the product owner's review.
The catalogs are `web/src/locales/ru.json` and `he.json` (English text → translation; plural entries are
objects of CLDR forms: ru `one/few/many/other`, he `one/two/other`). After editing, run
`cd web && npm run i18n:check` (it lists missing and unused keys; `npm run i18n:sync` adds missing keys as "").

Start with the strings below: the translators flagged them as uncertain. Known limitation: a key is the
English text, so one English word used in two senses shares a translation (e.g. "active" for an account
and for an organization, which differ in Russian gender). Where that reads wrong, give the English a
distinct wording in the code (as done for "Share of clicks" and "Administration").

## Flagged by the translators

- "Admin": one key for the menu section heading and the role; translated as the role (Администратор / מנהל). As a heading, Администрирование / ניהול would read better; may need separate keys.
- "is" (ConditionEditor rule row "When [field] is [value]"): ru «—»; he "שווה ל" (avoids gendered הוא/היא).
- "Grow" (menu section above Campaigns, Brand protection): Развитие / צמיחה (guesses).
- "Form relay": Пересылка ответов форм / העברת תשובות מטפסים.
- "inherits" / "inherits · now {value}" (plan editor): наследуется / בירושה (he may be unclear).
- "Fit to centered width" / "Toggle full window width": free translations.
- answer types radio/checkbox/text/textarea: переключатели / флажки / текст / многострочный текст; כפתורי בחירה / תיבות סימון / טקסט / טקסט ארוך.
- "Footer": Нижний колонтитул — maybe Подвал / Нижний текст for landing pages.
- "Max brand protections": «правил» added.
- "Move its {count} items…": pronoun Её / שלו refers to the organization.
- "Email": Эл. почта / אימייל (channel and form label).
- "OS": ru ОС; he spelled out מערכת הפעלה.
- "visitor's zone … ('' → UTC)" code hint: he arrow mirrored to ←.
- "From" / "To" (date fields): С / По; מתאריך / עד תאריך.
- "Matches:" (schedule's generated condition): Условие: / תנאי:.
- "Nothing" (Compare to): Не сравнивать / ללא.
- "Starting" (custom comparison start): Начало / תאריך התחלה.
- QR styles Dot/Dots/Square/Rounded/Extra rounded/Classy shared by dot and corner lists: noun forms.
- "Foreground": Цвет узора / צבע קדמי.
- "Slate" theme: Графит / צפחה.
- "blocked" (lowercase, URLs/users/orgs): masculine заблокирован (wrong for organizations); "Blocked" filter: Заблокировано.
- "Invited as {email}.": Приглашение для {email}. / ההזמנה מיועדת ל־{email}.
- "Scan me" (QR caption): he plural imperative סרקו אותי.
- "upgrade to unlock" vs "Upgrade to unlock": יש לשדרג כדי לפתוח / שדרוג לפתיחה.
- superadmin texts: ru masculine он/у него; he masculine מנהל־על, לו/אליו.
- "the organization" (fallback org name in invite texts) nominative организация / הארגון — check it fits "Join {org} on lnk.by".
- "this organization" fills a genitive slot: этой организации / הארגון הזה.
- "administrator" in "become a platform {administrator}" → instrumental администратором / מנהל.
- "will stop working immediately…" after a short URL: ru feminine (ссылка), he masculine (קישור).
- "{name} will be permanently deleted" (page): ru удалена, he יימחק.
- "invited by {name}", "Invited by": gender unknown — пригласил(а) / הוזמן ע״י.
- "(you)" / "you": he את/ה.
- "{name} links" (router name): «{name}: ссылки» / "קישורים — {name}".
- "Manage {list} →": «Управлять: {list} →».
- "Untitled {template}": «{template} без названия» / "{template} ללא שם".
- "L{level} · {name}": invented У{level} / ר{level} — maybe keep "L".
- PlanAdmin Floor / root / Seed: минимум / корень / базовый пакет; רף מינימלי / שורש / חבילת בסיס.
- "Price (cents)": he "מחיר (באגורות/סנטים)".
- "Downgrade": he "שנמוך".
- "Delete {count} selected": «Удалить выбранные ({count})» / "מחיקת הנבחרים ({count})".
- "Active" / "active" / "cancelled" / "deleted": ru gender differs for link (f), account (m), organization (f); masculine used for the lowercase statuses.
- "Created", "Scheduled", "Expired": ru assumes ссылка; he masculine.
- "{count} links clicked in this period": rephrased, a bit long.
- "{name} will be usable again.": ru «Доступ для {name} будет восстановлен.»
- "You're invited as an admin…": he masculine מנהל.
- "…Upgrade to add more.": he "לשדרוג כדי להוסיף עוד" — alternative "אפשר לשדרג כדי להוסיף עוד".
- "Threat screening key" / "Open Safety review →": check they match the screen names.
- "Premium feature": Платная возможность / יכולת בתשלום.

## Glossary used


| English | Russian | Hebrew |
|---|---|---|
| link / short link | ссылка / короткая ссылка | קישור / קישור מקוצר |
| long URL / target | длинная ссылка / адрес назначения (целевой адрес) | כתובת מלאה / כתובת היעד |
| key (of a short link), short code | код ссылки | קוד הקישור |
| custom code / alias | свой код | קוד מותאם |
| campaign | кампания | קמפיין |
| organization | организация | ארגון |
| member / admin / owner | участник / администратор / владелец | חבר/ה → use "משתמש" / מנהל / בעלים |
| superadmin | суперадминистратор | מנהל־על |
| plan (subscription) | тариф | תוכנית |
| Free (plan) | Бесплатный | חינם |
| page / landing page | страница / посадочная страница | דף / דף נחיתה |
| template | шаблон | תבנית |
| router / smart route | маршрутизатор / умный маршрут | נתב / ניתוב חכם |
| link hub | хаб ссылок | מרכז קישורים |
| link in bio | ссылки в профиле | קישורים בביו |
| visit card | визитка | כרטיס ביקור |
| click / clicks | клик / клики (переходы in analytics headings is fine) | קליק / קליקים |
| scan (QR) | сканирование | סריקה |
| QR code | QR-код | קוד QR |
| analytics | аналитика | אנליטיקה |
| statistics | статистика | סטטיסטיקה |
| referrer | источник перехода | מקור הפניה |
| breakdown | разбивка | פילוח |
| bot / bots | бот / боты | בוט / בוטים |
| period | период | תקופה |
| compare | сравнить / сравнение | השוואה |
| time zone | часовой пояс | אזור זמן |
| export | экспорт / экспортировать | ייצוא |
| brand protection | защита бренда | הגנת מותג |
| flagged / blocked URL | подозрительный / заблокированный адрес | כתובת חשודה / חסומה |
| moderation | модерация | ניהול תוכן → use "בקרה" |
| sign in / sign up / sign out | войти / зарегистрироваться / выйти | התחברות / הרשמה / התנתקות |
| password | пароль | סיסמה |
| invitation / invite | приглашение / пригласить | הזמנה / להזמין |
| settings | настройки | הגדרות |
| expires / expiry | истекает / срок действия | תפוגה / בתוקף עד |
| limit | лимит | מגבלה |
| upgrade | повысить тариф / перейти на тариф | שדרוג |
| entitlement / capability | возможность | יכולת |
| bundle | пакет | חבורה → use "חבילה" |
| condition | условие | תנאי |
| channel (contact) | канал связи | ערוץ |
| theme | тема оформления | ערכת נושא |
| language | язык | שפה |
| Your languages / All languages | Ваши языки / Все языки | השפות שלך / כל השפות |
| dashboard | панель | לוח בקרה |
| preview | предпросмотр | תצוגה מקדימה |
| (direct) / Direct / none | Прямые / без источника | ישיר / ללא מקור |
| Unregistered code | Незарегистрированный код | קוד לא רשום |

Statuses (adjectives): active – активна/активен (match the noun: ссылка f., аккаунт m., организация f.;
if unknown, use the neuter-free noun form like «Активные»/«Активно»? prefer a short adjective matching the
most likely noun from the file), blocked – заблокирован(а), pending – на рассмотрении / ממתין, approved –
одобрено / אושר, rejected – отклонено / נדחה. Hebrew status words: פעיל, חסום, בהמתנה, אושר, נדחה, בוטל, נמחק.

