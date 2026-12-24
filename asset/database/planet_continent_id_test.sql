-- 仅限 ldev 独立测试库 senspace_ldev_planet_id_test。由 TestPlanetContinentRegistration
-- 读取 ldev 配置、domain.Setup + d_util.InitTable 后导入。保留用户 900001 和测试钱包。
INSERT INTO sys_user (id, addr, planet_id, account_part)
VALUES (900001, '0x0000000000000000000000000000000000900001', 1001, 0)
ON DUPLICATE KEY UPDATE planet_id = 1001;
INSERT INTO pla_planet (id, owner_user_id, origin, name, status)
VALUES (1001, 900001, 'user', 'Planet-1001', 'active')
ON DUPLICATE KEY UPDATE owner_user_id = 900001;
