# Rowset GUI ve shell geliştirme incelemesi

## Yaklaşım

Core, bağlantı yetkileri ve metadata için ortak kaynak. Studio görsel inceleme
ve SQL hazırlama yüzü; `rowsetsh` aynı bağlantılarla çalışan, alışıldık komutları
koruyan terminal yüzü. Yeni yönetim kontrolleri SQL'i editörde taslak olarak açıyor.
Çalıştırma, Core'un mevcut yetki ve politika kontrollerinden geçiyor.

## Rakiplerden alınan kararlar

| Araç / kaynak | Yararlı yaklaşım | Rowset kararı |
| --- | --- | --- |
| [DBeaver tablo düzenleyici](https://dbeaver.com/docs/dbeaver/New-Table-Creation/) | Kolon, anahtar ve index bilgisi tek nesne bağlamında | Studio tablo inceleme paneli: Columns, Indexes, References, DDL |
| [DataGrip index yönetimi](https://www.jetbrains.com/help/datagrip/indexes.html) | Index kolonlarını seçip SQL'i inceleme | Sıralı kolon, ASC/DESC, UNIQUE ve motorun doğru CREATE/DROP sözdizimi |
| [TablePlus değişiklik önizlemesi](https://api.tableplus.com/docs/gui-tools/code-review-and-safemode) | GUI değişikliklerini gönderilmeden inceleme | Otomatik DDL yürütme yerine yeni sorgu sekmesinde SQL taslağı |
| [pgcli komutları](https://www.pgcli.com/commands) | `psql` alışkanlıklarını koruyan metadata komutları | `\d`, `\di`, `\indexes`, `\ddl`; Enter çalıştırır, boş Enter yeni prompt gösterir |
| [MongoDB getIndexes](https://www.mongodb.com/docs/manual/reference/method/db.collection.getindexes/) | Koleksiyonun gerçek index tanımı ve seçenekleri | İstenen koleksiyonda tembel yükleme; BSON sayı türleri korunur |
| [DbGate ürün yapısı](https://docs.dbgate.io/dbgate/) | Masaüstü ve tarayıcı arayüzlerinde ortak veri erişimi | Yerel Core + varsayılan tarayıcı + aynı Core'u kullanan bağımsız shell |
| [pgAdmin etkinlik ekranı](https://www.pgadmin.org/docs/pgadmin4/latest/dashboard.html) | Oturum ve kilitleri filtreleme; otomatik yenilemeyi yalnız görünürken çalıştırma | Sonraki sunucu yönetimi adımları motor bazında ve isteğe bağlı olmalı |

## Tamamlanan ilk paket

- Shell: küçük motor/PROD simgeleri, `[Enter] Run` biçiminde kısayollar,
  `\help` / F1, gerçek bağlantı kontrolü, `\status`, CSV/JSON/TXT sonuç kaydı.
- Boş Enter sorgu göndermeden yeni prompt gösterir; boş imleç yanıp söner. `clear`, `\clear` ve Ctrl+L yalnız etkin sekmenin
  çıktısını temizler; Ctrl+L sorgu taslağını, geçmişi ve son sonucu korur.
- Studio: tablo/koleksiyon inceleme paneli, index isimleri, PK/UNIQUE,
  INCLUDE, partial predicate, referanslar, DDL ve metadata yenileme.
- Index oluşturma ve silme SQL önizlemeleri; salt okunur bağlantıda yönetim
  kontrolleri sunulmaz. Varsayılan `deny_drop` politikası taslaklara da uygulanır.
- Shell: `\d sales.orders`, `\indexes sales.orders`, `\di`, `\ddl sales.orders`,
  `db.orders.getIndexes()` ve `db.getCollection('name').getIndexes()`.
- F4: etkin database başlangıçta seçilir; tablo içinde Tab kolon/index
  görünümünü değiştirir, Ctrl+U seçili nesneyi yerinde yeniler.
- PostgreSQL INCLUDE/predicate ve DESC/NULLS sırası ayrıştırması düzeltildi.
  MySQL prefix/DESC bilgisi ve NULL expression metadata'sı ele alındı.
- Studio'nun index normalizasyonunda INCLUDE/predicate alanlarının düşmesi
  düzeltildi. Kaydırma sırasında bağlam menüsü açıldığı satıra bağlı kalır.
- Core'un korumalı kapanışı SQL yanında MongoDB transaction'larını da sayar.
- Yerel kurulum güncellendi. Core zorunlu rollback yapılmadan yeniden başlatıldı;
  kayıtlı dört bağlantı ve test edilen Studio dosyaları doğrulandı.

## Doğrulama

- `go vet ./...`, Go test paketi ve app/engine/api race kontrolleri geçti.
- Studio lint, TypeScript/üretim derlemesi ve 130 birim testi geçti.
- Tarayıcı: PostgreSQL/MySQL/SQLite SQL üretimi, index inceleme, referanslar,
  SQL'i otomatik yürütmeme, dışarıdaki değişikliği yenileme, salt okunur
  kontroller ve MongoDB koleksiyon index'leri geçti; tarayıcı hatası görülmedi.
- Projedeki `npm run test:e2e:postgres` index yönetimi regresyonlarıyla genişletildi.
  Grid düzenleme, sorgu iptali, yeniden bağlanma ve yönetim kontrolleri geçti.
- `npm run test:e2e` ve `npm run test:e2e:idle` geçti; idle JavaScript ölçümü %0.
- Gerçek PTY: kolon/FK/comment inceleme, index/DDL, F4 geçiş/yenileme ve
  salt okunur MongoDB index yükleme geçti.
- Canlı PostgreSQL partial/INCLUDE/DESC index'i ve MongoDB büyük int64 filtre
  değerinin kayıpsız taşınması için depoya regresyon testleri eklendi.
- DuckDB'de üretilen bileşik index SQL'i çalıştırılıp shell'den keşfedildi.
- Windows ve Linux için CGO kapalı derleme geçti; bu sistemlerde canlı
  çalıştırma yapılmadı. SQL Server, MariaDB ve CockroachDB bu makinede canlı
  doğrulanmadı; sözdizimi/birim testleri ve mevcut motor testleri uygulanıyor.

## İkinci paket: gezinme, SQL yazımı ve tablo/kolon yönetimi

- Studio araması yüklenmiş tablo, kolon ve index isimlerini bulur; arama kapanınca
  ağacın önceki açık/kapalı durumu korunur. Kaydedilmiş ama açılmamış bağlantılara
  sırf explorer göründüğü için metadata bağlantısı kurulmaz.
- Çapraz database autocomplete, yalnız sorguda adı geçen desteklenen database'in
  şemasını yükler; bütün database'leri önceden taramaz.
- F4 shell gezgininde `/` / Ctrl+F filtreleme, parent seçimini koruma ve seçili
  tablo için Ctrl+D ile sorgu taslağı açma eklendi.
- Shell SQL girişinde anahtar kelime, string, sayı, quoted identifier ve yorum
  renkleri var. Gerçek editör metni/konumları değişmez; NO_COLOR korunur ve renk
  aralıkları aynı taslak için önbelleğe alınır.
- Yazarken 120 ms sonra öneriler açılır: keyword, FROM/JOIN tablosu, alias kolonu,
  prefix/fuzzy eşleşme. Tab ekler, Enter sorguyu çalıştırır. String/yorum içinde
  öneri açılmaz; eski taslak veya sekmenin gecikmiş yanıtı menüyü değiştirmez.
- MongoDB'de native metot, string ve sayı renkleri; koleksiyon, desteklenen metot,
  cursor zinciri ve filtre alanı önerileri eklendi. Alanlar `_id` ve kullanıcının
  sorgularında görülen isimlerden gelir; otomatik belge taraması yapılmaz. Alan
  bilgisi connection/database/koleksiyon kapsamında tutulur.
- Core `POST /connections/{id}/schema/script`: create-table, add-column,
  rename-table, rename-column, drop-table, drop-column. Veritabanına bağlanmadan
  SQL üretir; isimler motora göre quote edilir, tip/default girdileri doğrulanır.
- Studio database menüsünde Create table SQL, tablo incelemesinde kolon ekleme,
  tablo/kolon yeniden adlandırma ve DROP taslakları var.
- Shell'de şema değişiklikleri motorun native CREATE/ALTER/DROP komutlarıyla
  doğrudan çalıştırılır. Özel tablo/kolon yönetim komutları ve bunlara ait taslak
  hazırlama kodu/testleri kaldırıldı; görsel SQL hazırlama Studio'da kaldı.
- Başarılı DDL sonrasında shell metadata yenilenir; eski metadata isteği yeni
  şemayı ezemez. Studio mevcut DDL invalidation akışını kullanır.
- `deny_drop`, ALTER … DROP COLUMN/CONSTRAINT/DEFAULT işlemlerini de kapsar.
  Quoted `drop` isimleri, stringler ve yorumlar DROP işlemi sayılmaz.
- Studio'nun boş SQL ile bir bağlantıyı açması düzeltildi. Önceki karşılaştırmada
  eksik olarak söylenen şema/veri karşılaştırma ekranları zaten projede vardı;
  korunuyorlar, bu pakette yeni özellik olarak sayılmıyorlar.

### İkinci paket doğrulaması

- Tüm Go paketi, go vet, app/api/policy/sqlguard race kontrolleri geçti.
- Studio 133 test, lint ve üretim derlemesi geçti.
- PostgreSQL tarayıcı E2E: tablo oluşturma, kolon ekleme/yeniden adlandırma,
  geçersiz default doğrulama, otomatik sorgu göndermeme ve read-only kontrolleri geçti.
- MySQL tarayıcı/API E2E: oluşturma, kolon ekleme, tablo/kolon rename,
  Unicode/default değerleri, gerçek DROP sözdizimi ve Core DROP politikası geçti.
- Gerçek MongoDB PTY: native koleksiyon/metot/alan/zincir önerileri, renkler,
  read-only öneri kontrolü ve find sorgusu geçti.
- Gerçek SQLite PTY: yanıp sönen imleç, Enter, SQL renkleri, otomatik öneriler,
  Tab, native CREATE/ALTER işlemleri ve DROP politikası geçti.
- SQLite generator lifecycle testi üretilen SQL'i gerçekten çalıştırır.
- DuckDB canlı: ortak üreticiden gelen create/add/rename SQL'i CLI üzerinden
  çalıştırıldı; Unicode default ve boolean veriler doğrulandı.
- Masaüstü tarayıcı regresyonu: giriş, sorgu, transaction rollback ve sekmeler geçti.
- Windows ve Linux için CGO kapalı derleme geçti; canlı platform testi yapılmadı.

## Bilinen sınırlar

- MongoDB index incelemesi var; index oluşturma/silme yönetimi henüz yok.
- Mevcut kolon tip/nullability değiştirme, otomatik SQLite tablo rebuild ve dependency
  düzenleme yok. DuckDB ADD COLUMN için nullable kolon gerekir; SQLite ADD COLUMN
  zaman ifadesi default kabul etmez. Bu formlar taslak üretmeden hata gösterir.
- CHECK/constraint ayrıntılarının tam kaynağı DDL; bağımsız constraint editörü yok.
- Metadata, bağlanılan veritabanı kullanıcısının görebildiği kadardır. Kısmi
  introspection hataları uyarı olarak korunur; boş liste kesin yokluk sayılmaz.
- Oturum/lock yönetimi, rol/grant düzenleme ve native backup/restore bu pakette yok.
- Shell sonuçları bellektedir; yeniden açılan taslak yeniden çalıştırılmadan export edilmez.

## Enter ve imleç düzeltmesi

- Kullanıcı geri bildirimine göre boş Enter artık sorgu göndermeden yeni prompt gösterir.
- Ana editörde boş hücre üzerinde yanıp sönen imleç geri getirildi; eski placeholder harfi yok.
- Go app testleri, 133 Studio testi, üretim derlemesi ve gerçek SQLite PTY senaryosu geçti.
- Studio'da boş SQL taslağıyla bağlantı açma kontrolü düzeltildi. PostgreSQL tarayıcı
  testi; yönetim, salt okunur kontroller, kapalı ağaçta arama ve açılmayan bağlantıya
  metadata isteği göndermeme senaryolarıyla geçti.

## Kurulu sürüm

SQL/MongoDB renklendirme ve autocomplete ile Studio tablo/kolon yönetimi bu
bilgisayardaki uygulamaya kuruldu ve yerel imzası doğrulandı. Core zorunlu
rollback yapılmadan yeniden başlatıldı; dört kayıtlı bağlantının kimlikleri
öncesi/sonrası karşılaştırıldı. Yeni schema/script endpoint'i gerçek profilde
sorgu çalıştırmadan doğrulandı. Geçici management test konteynerleri kaldırıldı;
PostgreSQL/MongoDB Lite demoları korundu.

## Shell sadeleştirmesi

Kullanıcının tercihiyle shell'e özgü tablo/kolon SQL hazırlama katmanı, iki
ilgili kaynak/test dosyası, dispatch/state alanları ve yardım örnekleri kaldırıldı.
Shell native SQL kullanır; Studio'nun görsel tablo/kolon yönetimi korunur.
Go app testleri, üretim derlemesi ve geçici SQLite profilinde gerçek terminal
CREATE/ALTER, renklendirme/autocomplete, DROP politikası ve yardım ekranı kontrolü
geçti. Yeni binary kuruldu ve imzası doğrulandı; çalışan Core yeniden başlatılmadı.

## Kompakt shell ve README

- Boş promptta görünmeyen imlecin sebebi textarea'nın whitespace placeholder'ı
  kırpmasıydı. Placeholder kaldırılarak normal editör render akışı kullanıldı.
- Regresyon testi yalnız mode ayarını değil, görünür/gizli imleç karelerinin
  gerçekten farklı çizilmesini denetler. Gerçek PTY'de promptun imleç hücresi
  dört saniyede yedi kez değişti; sekme renkleri ölçüme dahil edilmedi.
- Küçük geometrik motor simgeleri okunur PG/MG/SQ motor etiketlerine dönüştü.
  Seçili sekme köşeli parantezle belirtilir; geniş ters renkli blok kaldırıldı.
- Prompt yalnız database adını gösterir. Boş Enter tek prompt satırı ekler;
  transcript satırları terminal genişliğine boşlukla doldurulmaz.
- README mevcut özellikleri kısa maddelerle anlatacak şekilde 86 satıra indirildi.
  Ayrıntılı kullanım, platform ve motor sınırları docs/usage.md içine taşındı.

## Bağlantı kimliği ve native MongoDB çıktısı

- Prompt bağlantı adı, motor, kayıtlı bağlantı kullanıcısı ve o anki database'i
  gösterir: PostgreSQL Lite [postgres · rowset@rowset_demo]>. Kullanıcı bilgisi
  yoksa uydurulmaz; database değişimi aynı satıra yansır. Dar terminalde önce
  bağlantı adı kısaltılarak kullanıcı/database bağlamı korunur.
- MongoDB find/aggregate sonuçları BSON belge dizisi, findOne tek belge/null,
  yazmalar acknowledged/insertedId/matchedCount gibi sonuç nesneleri gösterir.
  SQL tablo çerçevesi kullanılmaz. Show collections ve getIndexes native şekle
  göre çizilir. JSON/CSV satırları ve büyük sayı hassasiyeti korunur.
- BSON alan sırası, ObjectId, ISODate, Long, Decimal128, binary/regex/timestamp
  gibi türler display katmanında korunur. JavaScript çalıştırılmaz; terminal
  kontrol karakterleri escape edilir.
- Go test paketi ve app race kontrolleri geçti. PostgreSQL canlı terminalinde
  kullanıcı ve database değişimi; MongoDB canlı terminalinde sorgu/autocomplete
  ve geçici database'de BSON türleri, findOne/null, index/collection şekilleri
  ve JSON precision doğrulandı.
- Referans: https://www.mongodb.com/docs/mongodb-shell/reference/data-types/
- Kullanıcının isteğiyle güncelleme PR açılmadan doğrudan main'e gönderilecek.
