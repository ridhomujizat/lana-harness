# Rencana UX Lana untuk pengguna awam

Draf implementasi berdasarkan audit web `development` pada `1437ad46`, 21 Desember 2026. Temuan berasal dari preview dengan data contoh dan pemeriksaan kode. Urutan ini masih perlu diuji dengan pengguna.

## Hasil yang dituju

Pengguna baru bisa menghubungkan layanan AI, mengirim dokumen sebagai pesan pertama, memahami izin, lalu menemukan kembali hasilnya. Pengguna lama tetap bisa membuka alat teknis dan tautan yang sudah disimpan.

**Chat tetap bersih.** Pertahankan nama asisten, deskripsi singkat jika tersedia, dan kolom pesan di posisi sekarang. Tanpa contoh prompt, chip saran, kartu tugas, tur otomatis, atau banner permanen. Petunjuk muncul di dekat tindakan yang membutuhkannya dan hilang setelah masalah selesai. Pertahankan indikator pekerjaan aktif dan permintaan izin.

## Tahap 1 — Hilangkan hambatan langsung

### 1A. Perbaiki setup di ponsel

- [ ] Periksa lebar kartu akun, alamat email, daftar layanan tambahan, dan baris tombol di `views/setup-models.tsx` dan `styles/pages-gr8r/setup.css`. Izinkan teks membungkus dan pindahkan aksi ke baris baru saat ruang sempit.
- [ ] Bedakan status akun sudah masuk dengan akun yang dipilih untuk Lana. Pertahankan pilihan eksplisit. Saat tombol lanjut nonaktif, jelaskan tindakan yang diperlukan di dekatnya.
- [ ] Uji pada lebar 320, 375, 390, 768, dan 1280 piksel, dengan email panjang, daftar diperluas, dan formulir kunci API terbuka.

**Lulus jika** pengguna bisa memilih akun dan melanjutkan tanpa menggulir horizontal. Semua label dan tombol terlihat serta bisa diakses dengan keyboard.

### 1B. Izinkan dokumen pada pesan pertama

- [ ] Telusuri pembuatan sesi dan unggahan di `views/room-timeline.tsx` beserta API terkait. Pertahankan pemilih file dan drag-and-drop yang ada. Simpan file dalam draf lokal sebelum dikirim.
- [ ] Saat pengguna menekan Kirim, gunakan kembali sesi web yang sesuai atau buat satu sesi untuk percakapan tersebut. Unggah file sebelum mengirim pesan. Pastikan pesan dan file masuk ke asisten, proyek, dan topik yang sama.
- [ ] Cegah pengiriman ganda. Jika unggahan gagal sebagian, pertahankan teks dan pilihan file, tandai file yang gagal, dan sediakan coba lagi atau hapus. Jangan kirim pesan tanpa lampiran yang dimaksud.
- [ ] Uji batal sebelum kirim, pindah percakapan, klik ganda, koneksi putus, sesi lama, serta ruang yang hanya punya riwayat dari kanal lain.

**Lulus jika** pengguna bisa membuka chat baru, memilih PDF, mengetik permintaan, dan mengirim satu kali. Membatalkan pilihan file tidak membuat sesi kosong. Chat kosong tetap bebas dari konten promosi dan saran.

## Tahap 2 — Buat izin dan pemulihan mudah dipahami

### 2A. Permintaan izin

- [ ] Di `views/approval.tsx`, tampilkan tindakan, objek yang terdampak, dan cakupan izin dalam bahasa sehari-hari berdasarkan data yang dapat diverifikasi. Untuk perintah yang dampaknya tidak diketahui, tampilkan perintah asli dan nyatakan ketidakpastiannya.
- [ ] Utamakan Tolak dan Izinkan sekali. Tampilkan izin selama sesi sebagai opsi tambahan dengan penjelasan masa berlaku dan cakupannya. Pertahankan pemeriksaan risiko, batas waktu, dan verifikasi tambahan.
- [ ] Uji operasi berkas, perintah yang tidak dikenali, izin kedaluwarsa, penolakan, dan verifikasi tambahan. Pastikan tombol dapat digunakan dengan keyboard dan pembaca layar.

**Lulus jika** pengguna bisa menjelaskan tindakan dan lama izin sebelum menyetujui. Tidak ada penambahan hak akses atau perubahan aturan persetujuan di server.

### 2B. Pemulihan saat gagal

- [ ] Tinjau `views/welcome.tsx`, `forgot.tsx`, `setup.tsx`, dan `chats.tsx`. Jelaskan apa yang gagal, apa yang tersimpan jika diketahui, dan satu tindakan berikutnya.
- [ ] Untuk tautan kedaluwarsa, berikan jalur kembali ke login atau pemulihan yang tersedia. Bedakan petunjuk untuk aplikasi desktop dan layanan yang dijalankan lewat terminal.
- [ ] Tawarkan restart langsung hanya jika sesi berwenang dan layanan mendukungnya. Jelaskan dampak terhadap pekerjaan aktif sebelum konfirmasi. Jangan membuka akses restart dari halaman publik.

**Lulus jika** alur gagal selalu menawarkan jalan keluar yang dapat dijalankan, tanpa membocorkan informasi akun atau menghapus draf yang masih dapat dipertahankan.

## Tahap 3 — Persingkat setup awal

- [ ] Pertahankan pemilihan layanan AI secara eksplisit. Jika hanya satu akun siap, tonjolkan aksi untuk memakainya. Jelaskan kebutuhan akses dan kemungkinan biaya sebelum koneksi.
- [ ] Di `views/setup-models.tsx`, gunakan model rekomendasi yang valid untuk layanan terpilih. Jika tidak ada rekomendasi valid, minta pengguna memilih. Letakkan model cadangan dan model latar belakang di pengaturan lanjutan.
- [ ] Di `views/setup.tsx` dan `agent-setup-form.tsx`, sediakan asisten bawaan yang bisa langsung dipakai. Pertahankan izin awal yang meminta persetujuan. Ringkas pilihan akun dan izin sebelum menyimpan.
- [ ] Setelah berhasil, arahkan ke chat. Hindari kuis kebutuhan, galeri contoh, dan langkah personalisasi wajib.

**Lulus jika** pengguna dengan akun yang siap dapat mencapai chat tanpa mengatur model cadangan, folder, atau ID asisten. Uji juga akun belum tersedia, kunci salah, dan model rekomendasi tidak tersedia.

## Tahap 4 — Sederhanakan navigasi secara bertahap

- [ ] Uji prototipe sidebar ringkas berisi Beranda, Chat, Proyek, Tugas, Kalender, dan Pengaturan. Di Tugas, bedakan alur otomatis dan jadwal. Pastikan riwayat tetap mudah ditemukan dari Chat.
- [ ] Sediakan satu akses ke navigasi lengkap. Pertahankan preferensi pengguna lama, rute lama, tautan langsung, dan pintasan. Jangan sembunyikan penanda pekerjaan yang menunggu keputusan.
- [ ] Pertahankan Chat sebagai halaman awal. Uji Beranda yang memprioritaskan tindakan tertunda, pekerjaan aktif, dan hasil terbaru. Pindahkan statistik terperinci ke Penggunaan & Biaya dengan label estimasi yang jelas.
- [ ] Gunakan istilah konsisten untuk asisten, percakapan, dan layanan AI. Contoh label di dokumen ini memakai bahasa Indonesia. Penerjemahan seluruh produk berada di luar lingkup rencana ini.

**Lulus jika** pengguna baru bisa menemukan hasil lama dan pekerjaan yang menunggu izin. Pengguna lama tetap bisa membuka Workbench, Router, dan laporan biaya melalui tautan tersimpan. Terapkan navigasi ringkas sebagai default setelah uji pengguna mendukungnya.

## Verifikasi dan urutan rilis

Semua jalur UI di atas relatif terhadap `web/ui/src/`. Kerjakan 1A dan 1B sebagai perubahan terpisah. Prioritaskan 2A setelahnya. Tahap 3 menggunakan perbaikan layout dari 1A. Validasi prototipe tahap 4 sebelum mengubah navigasi produksi.

- [ ] Tambahkan tes regresi per perubahan. Jalankan tes UI terkait dan pemeriksaan TypeScript di lingkungan Nix. Jika API sesi berubah, uji pembuatan sesi, kepemilikan lampiran, dan percobaan ulang di backend.
- [ ] Bandingkan tampilan chat kosong, chat aktif, dan chat dengan izin tertunda pada desktop dan ponsel dalam tema terang dan gelap.
- [ ] Uji dengan lima pengguna nonteknis menggunakan akun uji dan dokumen contoh. Beri tujuan tanpa menunjukkan tombol. Catat waktu, salah klik, permintaan bantuan, dan salah tafsir izin.
- [ ] Target awal untuk uji coba adalah minimal empat dari lima peserta berhasil mengirim permintaan beserta PDF tanpa bantuan dalam dua menit sejak layanan terhubung. Jika ada peserta salah memahami dampak izin, revisi dialog dan uji ulang sebelum rilis.

Target tersebut merupakan usulan evaluasi dan belum diukur.
