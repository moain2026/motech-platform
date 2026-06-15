# 🧠 LEARNINGS — Motech Platform

> دروس مُستخلَصة من جلسات العمل. يحدّثه وكيل **Hermes** تلقائياً.
> الصيغة: `[التاريخ] الدرس — السياق — الحل/القاعدة`

---

## مفاتيح التشفير
- `[2026-06-05]` تغيير `MOTECH_KEY_ENCRYPTION_KEY` بعد إنشاء عملاء يكسر فك التشفير → **اضبطه مرة واحدة فقط** قبل أول عميل. (ADR-008)

## NetBird
- `[2026-06-05]` NetBird Cloud free يرفض `protocol:"ssh"` (422) — أقدم من v0.61 → **OpenSSH أساسي، NetBird SSH لاحقاً**.
- `[2026-06-05]` NetBird المدمج يستخدم port 22022 (ليس 22)، JWT auth افتراضياً، يحتاج `--disable-ssh-auth` لمصادقة المفتاح فقط.

## أجهزة العملاء (Windows)
- `[2026-06-05]` بعض الأجهزة تحجب SYSTEM scheduled tasks (Last Result 267011) → **الـ agent يعمل كـ INTERACTIVE USER** عبر LogonTrigger+BootTrigger+InteractiveToken.
- `[2026-06-05]` تصلّب logToFile: io.Discard أولاً، لا تكتب لـ stderr أبداً.

## النشر / التشغيل
- `[2026-06-05]` Caddy يعمل كمستخدم `caddy` ولا يقرأ `/home/work/` → للملفات الثابتة انشر في `/var/www/`، وللخدمات استخدم `reverse_proxy`.

---
_أضف دروساً جديدة أعلى كل قسم. حافظ على الإيجاز._

## الحالة (online/offline) — أُصلح 2026-06-09
- `[2026-06-09]` الحالة كانت تُخزَّن كنص ثابت ولا تنتهي → عميل متوقّف يبقى "online" للأبد. **الإصلاح:** دالة `effectiveStatus(stored, last_seen)` تُحسب وقت العرض (ListClients/GetClient)، عتبة `offlineThreshold=60s` (3 heartbeats مفقودة). pending/disabled لا تتأثر.
- `[2026-06-09]` اختبار E2E على لينكس: ممكن بناء الـ agent لـ linux (`go build ./cmd/agent`) وتشغيله على هذا الـ VM (NetBird متصل أصلاً) — register + heartbeat + rotate حقيقية. تثبيت المفاتيح/الخدمة = no-op على لينكس (آمن). agent.json يُحفظ في مسار ويندوز ثابت حتى على لينكس (hardcoded).

## اختبار SSH حقيقي في بيئة الـVM — 2026-06-09
- `[2026-06-09]` تأكيد E2E حقيقي للـ SSH على الـVM: مفتاح ولّده backend (فُكّ تشفيره من DB) → ركّبته في `~/.ssh/authorized_keys` → SSH نجح فعلياً. التدوير: المفتاح القديم → `Permission denied`، الجديد → نجح. (أثبت توليد المفتاح + التشفير/الفك + التدوير end-to-end).
- `[2026-06-09]` تذبذب: SSH عبر NetBird self-IP (الـVM لنفسه) قد يعمل timeout أحياناً (self-routing). للاختبار المحلي استخدم 127.0.0.1 — نفس sshd ونفس منطق المفاتيح.

## درس كبير من البحث العميق — 2026-06-09
- `[2026-06-09]` **الـ exe لم يكن يكرش.** "لا مخرجات / exit 1" سببها بيئة الاختبار: bash→ssh→Cloudflare quick-tunnel→sshd-on-Windows(PowerShell default shell)→cmd /c. الحل: (1) DefaultShell=cmd.exe على ويندوز، (2) بيئة اختبار حقيقية (QEMU/Azure) بدل النفق. الكود متين.
- `[2026-06-09]` Windows OpenSSH default shell = PowerShell منذ 2019 → يعيد تفسير الاقتباس مرتين. للأتمتة: اضبط DefaultShell=cmd عبر HKLM\SOFTWARE\OpenSSH.
- `[2026-06-09]` لوميض النوافذ صفر: ابنِ نسخة الخدمة بـ `-H windowsgui` (مو بس CREATE_NO_WINDOW للأطفال). cmd/agent حالياً console subsystem.
- `[2026-06-09]` ACL بالأسماء ('Administrators') يكسر على ويندوز غير الإنجليزي → استخدم SID (*S-1-5-32-544 / *S-1-5-18). حرج لقاعدة عملاء عربية.

## معلومات الاتصال (IP/المفاتيح) لا تظهر في الداش بورد — أُصلح 2026-06-15
- `[2026-06-15]` **السبب الجذري (مؤكَّد ومُختبَر):** `Connection` handler يستخدم `SELECT * FROM netbird_links` مع `db.Get(&nb)` و struct `models.NetbirdLink` كان **ناقص العمودين `ssh_enabled` و `ssh_applied`** (أُضيفا في migrations 004/005). sqlx يفشل الصف كله بخطأ `missing destination name ssh_enabled` (مُبتلع بـ `_ =`) → `nb.PeerID=nil` → الـ API يرجّع `<netbird-ip-pending>` رغم وجود الـ IP في الـ DB ⇒ الداش بورد يعرض IP/مفتاح فارغ/وهمي. **الحل:** إضافة الحقلين للـ struct.
- `[2026-06-15]` **درس تشغيلي حرج:** `go build ./...` يتحقق فقط ولا يكتب البايناري الذي يشغّله systemd (`backend/server`). بعد أي تعديل لازم: `go build -o server ./cmd/server` ثم `systemctl --user restart motech-backend`. وإلا الإصلاح لا يصل للخدمة الحيّة (ضيّعت دورة كاملة بسبب هذا).
- `[2026-06-15]` قاعدة عامة: أي `SELECT *` على جدول يتطور عبر migrations = هشّ. إمّا تُحدَّث الـ struct مع كل migration، أو يُستبدل بـ SELECT صريح للأعمدة المطلوبة.

## تدقيق شامل + تصليب 2026-06-15
- `[2026-06-15]` **قاعدة:** `SELECT *` + `db.Get(struct)` هشّ مع أي migration يضيف عمود. الحل المعتمد: helper واحد بأعمدة صريحة (`getNetbirdLink`) + COALESCE للأعمدة الجديدة + عدم ابتلاع الخطأ (`log` بدل `_ =`).
- `[2026-06-15]` **rate-limit للـ login:** middleware داخلي بلا تبعيات (fixed-window per-IP، 5/دقيقة) + 429+Retry-After. مُختبَر unit + live.
- `[2026-06-15]` **fail-fast للأسرار:** `config.validate()` يرفض التشغيل في `APP_ENV=production` لو `JWT_SECRET`/`MASTER_KEY` ضعيفة/افتراضية. dev يحذّر فقط. مُختبَر.
- `[2026-06-15]` **سجل النشاط:** `Connection` (GET) كان يسجّل "نسخ" عند كل فتح modal → ضخّم السجل. الحل: فصل العرض (GET، بلا تسجيل) عن النسخ الحقيقي (POST `/connection/copied` من زر النسخ). مُختبَر: فتح modal لا يزيد العداد، الضغط على نسخ يزيده +1.
- `[2026-06-15]` **درس:** لا تُعالج "خطأ" قبل إثباته بالبيانات — مفاتيح pending-rotation بدت عالقة لكنها صحيحة لعملاء pending (تنتظر أول تثبيت). فحص الـ DB منع لمساً خاطئاً كان سيكسر التسجيل.

## التثبيت كـ Administrator + اختبار E2E حيّ — 2026-06-15
- `[2026-06-15]` **إجبار Administrator:** الـ GUI installer كان أصلاً فيه `requireAdministrator` في الـ manifest (مدمج في .syso، مؤكَّد بـ strings على الـ exe → UAC يطلب الرفع). أضفت طبقة ثانية: `EnsureElevated()` (runtime) تتحقق من token elevation وتعيد تشغيل نفسها بـ ShellExecuteW verb=runas لو لم تكن مرفوعة. تُتخطّى لمسار `run` الخلفي (الخدمة SYSTEM أصلاً) لتجنّب حلقة UAC في Session 0.
- `[2026-06-15]` **E2E حيّ مؤكَّد:** create client → register (linux agent على VM، NetBird Already connected) → heartbeat يبلّغ peer_id → connection يعرض IP حقيقي + `netbird ssh` صحيح + ssh_enabled/applied=t. التعطيل: الباكند يستدعي DeletePeer (مرئي باللوق)، يعالج "peer not found" بأمان، status→disabled. صلاحية DELETE على NetBird مؤكَّدة (404 لا 403).
- `[2026-06-15]` **سلوك مرصود:** عند فشل DeletePeer، `peer_id/ssh_*` لا تُمسح (تُمسح فقط في فرع النجاح) — صحيح لـ peer حقيقي، آمن للفشل. ⚠️ peer الـ VM = `genspark-vm` (100.95.239.254 وقتها) — لا تعطّل عميلاً يحمل IP الـ VM وإلا يُحذف peer الـ VM نفسه.

## التشغيل في الخلفية / منع الموظف من قطع الاتصال — 2026-06-15
- `[2026-06-15]` **توضيح معماري مهم:** نفق NetBird الفعلي تحمله **خدمة NetBird على ويندوز** (تُسجَّل عبر `netbird service install` + `netbird up`)، وليس تطبيق الـ tray/اللوحة. إغلاق الموظف لنافذة/أيقونة NetBird **لا** يقطع النفق — الخدمة تستمر بالخلفية وتبدأ مع الإقلاع كـ SYSTEM. (سبب شكوى "إذا أغلق اللوحة ينقطع" غالباً: تثبيت يدوي عبر الـ tray بتسجيل تفاعلي بدل الخدمة بـ setup-key.)
- `[2026-06-15]` **التصليب المضاف (`hardenNetbirdService`):** بعد نجاح `netbird up`، نضبط خدمة NetBird عبر sc.exe: `start=auto` + `failure ... actions=restart/5000/.../10000 reset=86400`. النتيجة: حتى لو أوقف الموظف الخدمة، ويندوز يعيد تشغيلها تلقائياً. الوصول مضمون 24/7. best-effort (يُسجَّل عند الفشل، غير قاتل).
- `[2026-06-15]` agent موتك نفسه (heartbeat) يعمل عبر Scheduled Task (InteractiveToken + BootTrigger + RestartOnFailure) — مستقل عن خدمة NetBird؛ الاثنان معاً = اتصال + إبلاغ حالة دائمان.

## الاختفاء التلقائي + المزامنة المتأخرة (sync-later) — 2026-06-15
- `[2026-06-15]` **auto-hide:** الـ GUI installer كان يبقى مفتوحاً ويطلب من المستخدم الإغلاق. الآن بعد نجاح التفعيل ينتظر 4s (ليقرأ "✓ متصل") ثم يغلق نفسه تلقائياً (`mw.Close()`). الخلفية (خدمة NetBird + Scheduled Task) تكمل العمل بصمت — الموظف لا يرى شيئاً بعدها.
- `[2026-06-15]` **sync-later resilience:** الفجوة كانت: لو سجّل التثبيت لكن فشل الانضمام لـ NetBird (نت ضعيف)، الـ run loop (الذي تشغّله الـ Task عند الإقلاع) كان يعمل heartbeat فقط ولا يعيد المحاولة للانضمام → الجهاز يبقى غير قابل للوصول للأبد. الحل: `ensureJoined()` يُستدعى عند بدء الـ loop + كل 15 heartbeat (~5 دقائق): لو لا يوجد peer IP يعيد `JoinNetbird` (idempotent) + `SetupAccess`. الآن "ثبّت الآن، يتزامن لاحقاً" يعمل فعلاً.
- `[2026-06-15]` كتبت `planning/RISK_ANALYSIS.md`: 19 خطراً مع حالة المعالجة + 3 نقاط فشل مركزية (NetBird Cloud, Backend/DB, مفتاح التشفير).

## مراجعة استشارية + إصلاحات أمنية حرجة — 2026-06-15
- `[2026-06-15]` **مراجعة بوكيلين (Opus 4.8) أمان + معمارية:** كشفت 3 CRITICAL + 6 HIGH. النتائج الموحّدة في planning/CONSULTANT_REVIEW_2026-06-15.md.
- `[2026-06-15]` **C-1 (حُلّ):** `Connection` (GET) كان يرجّع المفتاح الخاص المفكوك في كل فتح modal بلا تسجيل → سرقة أسطول كاملة بتوكن واحد. الحل: أزيل المفتاح من Connection نهائياً؛ يُجلب فقط عبر `/private-key` (مُسجَّل) عبر زر "إظهار المفتاح" في اللوحة.
- `[2026-06-15]` **C-2 (حُلّ):** اشتراط MOTECH_KEY_ENCRYPTION_KEY = 32 بايت مُرمّزة base64/hex (رفض passphrase) — مُفعّل في production عبر isStrong32ByteKey.
- `[2026-06-15]` **C-3 (مُخفّف):** توكن الوكيل 365d→90d (تقليل blast radius؛ revocation كامل = follow-up).
- `[2026-06-15]` **H-4 (حُلّ):** CreateClient كان يستدعي NetBird API داخل DB tx → استنزاف pool. نُقل خارج الـ tx (قبل Beginx).
- `[2026-06-15]` **H-5 (حُلّ):** randToken كان يستخدم 48 بت فقط من 144؛ الآن كل الـ 18 بايت (9 مجموعات، 36 hex).
- `[2026-06-15]` **M-1 (حُلّ):** burn التوكن صار ذرّياً (UPDATE...WHERE used_at IS NULL + RowsAffected) — أغلق race الاستخدام المزدوج.
- `[2026-06-15]` **M-2 (حُلّ):** أخطاء burn/set-online في AgentRegister تُسجَّل بدل ابتلاعها.

## H-3: تدوير المفتاح أصبح آمناً للأجهزة offline — 2026-06-15
- `[2026-06-15]` **الخطورة مؤكّدة:** RotateKey كان `DELETE FROM ssh_keys` للقديم فوراً ثم INSERT الجديد (rotated_at NULL). الجديد لا يصل الجهاز إلا في heartbeat تالٍ وفقط لو online → جهاز offline/نت ضعيف يبقى بلا مفتاح OpenSSH صالح (القديم انحذف، الجديد ما انركّب). NetBird SSH الأساسي ما يتأثر، لكن مسار المفتاح ينكسر + فقدان بيانات.
- `[2026-06-15]` **الحل (atomic، مُختبَر E2E):** RotateKey يحوّل القديم `active=false` (rollback) بدل الحذف. AgentHeartbeat عند `rotated_ok=true` يفلِب rotated_at=now() للجديد **ثم** يحذف المفاتيح inactive (active=false). يحافظ على ثابت "مفتاح active واحد" الذي تعتمده استعلامات heartbeat. اختبار: rotate→القديم باقٍ inactive؛ heartbeat بلا ack→القديم باقٍ؛ heartbeat بـ ack→الجديد مؤكّد + القديم مُطهَّر.

## التحديث الذاتي (Auto-Update) — مُنفّذ 2026-06-15
- `[2026-06-15]` **تصميم استشاري (Opus 4.8):** backend-authoritative signed-manifest pull عبر الـ heartbeat. تحقّق ثلاثي قبل تشغيل أي exe: (1) HTTPS، (2) SHA-256، (3) توقيع Ed25519 من الباكند على version|sha256، (4) Authenticode على ويندوز (subject=Al-Abbasi + Valid). التصميم الكامل في planning/AUTOUPDATE_DESIGN.md.
- `[2026-06-15]` **مفتاحان مستقلان:** Ed25519 (الباكند يصرّح بالهاش، خاص في .env UPDATE_SIGN_KEY، عام مضمّن في الـ agent) + Authenticode (Al-Abbasi بنى الـ exe). دفاع بعمق — اختراق أحدهما لا يكفي لتحديث مسموم.
- `[2026-06-15]` **النسخة عبر ldflags:** `-X .../agent.Version=X.Y.Z` في build.sh (VERSION=2.0.0 افتراضياً). dev build لا يحدّث أبداً.
- `[2026-06-15]` **swap على ويندوز:** لا يمكن استبدال exe جاري → الـ exe الجديد (المُتحقَّق) يُشغَّل بـ `--apply-update`: ينتظر خروج الأب → backup (.bak) → rename ذرّي (نفس المجلد) → إعادة تسجيل/تشغيل الـ Scheduled Task → التحقق أن الجديد يشتغل خلال 60s → rollback من .bak عند الفشل.
- `[2026-06-15]` مُختبَر: التوقيع الصحيح مقبول، المُتلاعَب مرفوض، منطق النسخ (upgrade/same/dev) صحيح، البناء (linux+windows) نظيف. الـ swap الفعلي يحتاج اختبار ويندوز (CI).
