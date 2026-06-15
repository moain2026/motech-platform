# 🧪 مراجعة استشارية موحّدة — 2026-06-15

> اختبار شامل + مراجعة مستقلّة من مستشارَين (أمان + معمارية، كلاهما Opus 4.8) يقرآن الكود الفعلي.
> تم التقاطع بين التقريرين لتوحيد النتائج وترتيبها بالأولوية.

## نتائج الاختبار الآلي (✅ كلها نجحت)
- البناء: backend + agent + windows cross-compile (3 exe) نظيف، vet نظيف، الاختبارات تمر.
- الأمان (5 حالات): login صحيح 200 / خطأ 401 / بلا توكن 401 / بتوكن 200 / endpoint وكيل بتوكن admin → 401.
- CRUD + connection + activity: سليم.
- سلامة البيانات: لا orphans، لا مفاتيح مكرّرة، 8/8/8.

---

## 🔴 CRITICAL (اتفق عليها التحليلان — إصلاح فوري)

### C-1 — تسريب المفاتيح الخاصة عبر `Connection` (GET) بلا تسجيل
`handlers.go` Connection يرجّع المفتاح الخاص المفكوك في **كل** فتح modal، وبلا تسجيل. أي توكن admin مسروق / XSS = سرقة مفاتيح كل الأسطول (20-1000 جهاز) بسكربت بسيط.
**الإصلاح:** عدم إرجاع المفتاح الخاص في `Connection` إطلاقاً (الأساس NetBird SSH بلا مفتاح). إبقاء كشف المفتاح فقط في `PrivateKey` (مع تسجيل + لاحقاً step-up).

### C-2 — اشتقاق MASTER_KEY = `sha256(string)` بلا KDF
`crypto.go` deriveKey مجرد sha256 لسلسلة، بلا salt/Argon2. لو تسرّب الـ DB → brute-force offline للمفتاح → فك كل المفاتيح.
**الإصلاح:** اشتراط MASTER_KEY = 32 بايت entropy مُرمّزة base64/hex (رفض passphrases الضعيفة) + التحقق من الطول المفكوك.

### C-3 — توكن الوكيل 365 يوم + `peer_id` يثق به الباكند عمياً
توكن الوكيل سنة كاملة على الجهاز، والـ heartbeat يقبل `peer_id` من العميل بلا تحقّق → سرقة التوكن = إعادة توجيه جلسة SSH الأدمن لـ peer مهاجم + بقاء سنة.
**الإصلاح:** تقصير TTL + revocation check، والتحقق من `peer_id` مقابل ما يبلّغه NetBird فعلاً للعميل.

## 🟠 HIGH (مشتركة)
- **H-1:** الأسرار الضعيفة fallback مدمجة + fail-fast فقط في production. **الحل:** secure-by-default — ارفض البدء بلا أسرار إلا في `APP_ENV=development` صريح.
- **H-2:** user enumeration في login (timing) + X-Forwarded-For قابل للتزوير (المنفذ 8080 عام). **الحل:** dummy bcrypt دائماً + لا تثق بـ XFF إلا من proxy معروف + أغلق 8080 المباشر.
- **H-3 (معمارية):** RotateKey يحذف المفتاح القديم قبل تأكيد الوكيل → فشل التدوير يقفل الجهاز. **الحل:** أبقِ المفتاح القديم active=false حتى rotated_ok.
- **H-4 (معمارية):** CreateClient يستدعي NetBird API داخل DB transaction → يستنزف الـ pool. **الحل:** أنشئ setup key قبل Beginx.
- **H-5:** entropy التوكن 48 بت فقط (12 hex من 18 بايت) + لا rate-limit على register/setup. **الحل:** استخدم الـ 18 بايت كاملة + rate-limit.
- **H-6:** JWT بلا iss/aud + سرّ واحد للأدمن والوكيل. **الحل:** iss/aud + (مثالياً) سرّان منفصلان.

## 🟡 MEDIUM (مختارة)
- M-1: setup-token one-time use فيه race (check-then-set غير ذرّي) → اجعله UPDATE...WHERE used_at IS NULL ذرّي.
- M-2: أخطاء DB مُبتلَعة في AgentRegister/Heartbeat (مثلاً burn token) → سجّل + اجعل register transactional.
- M-3: PeerLiveStatus يضرب /api/peers في كل تحديث قائمة بلا cache → TTL cache 10s.
- M-4: migration runner بلا schema_migrations/tx لكل ملف → أضف تتبّع نسخ.
- M-5: SELECT * باقٍ في clients/admins/setup_tokens → طبّق الأعمدة الصريحة.
- M-6: installAuthorizedKey tag matching بـ Contains("motech-agent") هشّ → sentinel صريح.

## ما هو مُتقَن (DONE WELL)
- فصل توكن admin/agent، bcrypt، AES-256-GCM، sqlx parameterized (لا SQL injection).
- helper getNetbirdLink (قتل SELECT* بعد الحادثة)، rate-limit على login، fail-fast، rotation state machine + tests، ensureJoined self-heal، تصليب خدمة NetBird.
- البناء/vet/test نظيفة، portability عبر DATABASE_URL/NETBIRD_API_URL.

## خطة التنفيذ (الأولوية)
1. C-1 (فوري، سهل): إزالة المفتاح الخاص من Connection.
2. C-2 (سهل): تحقّق MASTER_KEY = 32 بايت مُرمّزة.
3. H-1 (سهل): secure-by-default للأسرار.
4. H-3 (متوسط): RotateKey لا يحذف القديم حتى التأكيد.
5. H-4, H-5, H-2, M-1 ... تدريجياً.
