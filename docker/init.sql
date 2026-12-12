-- Only on first initialization of the local PostgreSQL volume.
\getenv password GALLERY_DB_PASSWORD
CREATE ROLE gallery LOGIN PASSWORD :'password';
ALTER DATABASE gallery OWNER TO gallery;
