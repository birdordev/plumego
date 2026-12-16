CREATE SCHEMA IF NOT EXISTS plumego_privilege_inventory;
CREATE USER 'plumego_grant_projection'@'localhost' ACCOUNT LOCK;

GRANT SELECT (
    User, Host, Grant_priv, User_attributes,
    Alter_priv, Alter_routine_priv, Create_priv, Create_routine_priv,
    Create_tmp_table_priv, Create_view_priv, Delete_priv, Drop_priv, Event_priv,
    Execute_priv, Index_priv, Insert_priv, Lock_tables_priv, References_priv,
    Select_priv, Show_view_priv, Trigger_priv, Update_priv
) ON mysql.user TO 'plumego_grant_projection'@'localhost';

CREATE DEFINER = 'plumego_grant_projection'@'localhost' SQL SECURITY DEFINER
VIEW plumego_privilege_inventory.global_sources AS
SELECT User AS account_user, LOWER(Host) AS account_host,
       (Grant_priv = 'Y') AS grant_option,
       CONCAT_WS(',',
           IF(Alter_priv='Y','ALTER',NULL), IF(Alter_routine_priv='Y','ALTER ROUTINE',NULL),
           IF(Create_priv='Y','CREATE',NULL), IF(Create_routine_priv='Y','CREATE ROUTINE',NULL),
           IF(Create_tmp_table_priv='Y','CREATE TEMPORARY TABLES',NULL), IF(Create_view_priv='Y','CREATE VIEW',NULL),
           IF(Delete_priv='Y','DELETE',NULL), IF(Drop_priv='Y','DROP',NULL), IF(Event_priv='Y','EVENT',NULL),
           IF(Execute_priv='Y','EXECUTE',NULL), IF(Index_priv='Y','INDEX',NULL), IF(Insert_priv='Y','INSERT',NULL),
           IF(Lock_tables_priv='Y','LOCK TABLES',NULL), IF(References_priv='Y','REFERENCES',NULL),
           IF(Select_priv='Y','SELECT',NULL), IF(Show_view_priv='Y','SHOW VIEW',NULL),
           IF(Trigger_priv='Y','TRIGGER',NULL), IF(Update_priv='Y','UPDATE',NULL)
       ) AS privileges,
       COALESCE(JSON_EXTRACT(User_attributes,'$.Restrictions'),JSON_ARRAY()) AS restrictions
FROM mysql.user;
